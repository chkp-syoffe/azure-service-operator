// Copyright (c) Microsoft Corporation.
// Licensed under the MIT License.

package arm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	. "github.com/onsi/gomega"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	network "github.com/Azure/azure-service-operator/v2/api/network/v1api20240301"
	"github.com/Azure/azure-service-operator/v2/internal/genericarmclient"
	asometrics "github.com/Azure/azure-service-operator/v2/internal/metrics"
	"github.com/Azure/azure-service-operator/v2/internal/reconcilers"
	"github.com/Azure/azure-service-operator/v2/internal/resolver"
	"github.com/Azure/azure-service-operator/v2/internal/testcommon/creds"
	"github.com/Azure/azure-service-operator/v2/internal/util/kubeclient"
	"github.com/Azure/azure-service-operator/v2/pkg/common/annotations"
	"github.com/Azure/azure-service-operator/v2/pkg/genruntime"
	"github.com/Azure/azure-service-operator/v2/pkg/genruntime/conditions"
)

func TestCreateOnceReservation(t *testing.T) {
	t.Parallel()
	g := NewGomegaWithT(t)
	ctx := context.Background()
	scheme := runtime.NewScheme()
	g.Expect(network.AddToScheme(scheme)).To(Succeed())
	pip := &network.PublicIPAddress{ObjectMeta: metav1.ObjectMeta{Name: "pip", Namespace: "default", UID: "pip-uid", Annotations: map[string]string{annotations.CreateOnce: "true"}}}
	c := kubeclient.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(pip).WithObjects(pip).Build())
	g.Expect(c.Get(ctx, client.ObjectKeyFromObject(pip), pip)).To(Succeed())
	stale := pip.DeepCopy()
	instance := func(obj *network.PublicIPAddress) *azureDeploymentReconcilerInstance {
		return &azureDeploymentReconcilerInstance{Obj: obj, ARMOwnedResourceReconcilerCommon: reconcilers.ARMOwnedResourceReconcilerCommon{
			ReconcilerCommon: reconcilers.ReconcilerCommon{KubeClient: c}}}
	}
	first := instance(pip)
	writeCtx, err := first.reserveCreateOnce(ctx)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(writeCtx).NotTo(BeNil())
	live := &network.PublicIPAddress{}
	g.Expect(c.Get(ctx, client.ObjectKeyFromObject(pip), live)).To(Succeed())
	g.Expect(live.Annotations).To(HaveKeyWithValue(annotations.CreateOnceAttempt, string(pip.UID)))
	// A concurrent reconcile with a stale resource version cannot reserve another PUT.
	_, err = instance(stale).reserveCreateOnce(ctx)
	g.Expect(apierrors.IsConflict(err)).To(BeTrue())
	// Restart and policy/opt-in changes cannot reopen the initial-write window.
	delete(live.Annotations, annotations.CreateOnce)
	restarted := instance(live)
	action, _, err := restarted.DetermineCreateOrUpdateAction()
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(action).To(Equal(CreateOrUpdateActionObserveCreateOnce))
	_, err = restarted.reserveCreateOnce(ctx)
	g.Expect(err).To(MatchError(ErrCreateOnceAttemptReserved))
	// An in-flight ARM operation may still be polled; it does not resubmit a PUT.
	SetPollerResumeToken(live, "poller-id", "poller-token")
	action, _, err = restarted.DetermineCreateOrUpdateAction()
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(action).To(Equal(CreateOrUpdateActionMonitorCreation))
}

func TestCreateOnceWithoutPersistedIdentityFailsClosed(t *testing.T) {
	t.Parallel()
	g := NewGomegaWithT(t)
	pip := &network.PublicIPAddress{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{annotations.CreateOnce: "true"}}}
	instance := &azureDeploymentReconcilerInstance{Obj: pip}
	_, err := instance.reserveCreateOnce(context.Background())
	g.Expect(err).To(MatchError(ErrCreateOnceIdentityMissing))
}

func TestCreateOnceDoesNotChangeOrdinaryManagedResources(t *testing.T) {
	t.Parallel()
	g := NewGomegaWithT(t)
	pip := &network.PublicIPAddress{}
	instance := &azureDeploymentReconcilerInstance{Obj: pip}
	ctx := context.Background()
	returned, err := instance.reserveCreateOnce(ctx)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(returned).To(Equal(ctx))
	g.Expect(pip.Annotations).To(BeEmpty())
	action, _, err := instance.DetermineCreateOrUpdateAction()
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(action).To(Equal(CreateOrUpdateActionBeginCreation))
}

func TestCreateOnceDisablesHTTPWriteRetries(t *testing.T) {
	t.Parallel()
	g := NewGomegaWithT(t)
	ctx := context.Background()
	scheme := runtime.NewScheme()
	g.Expect(network.AddToScheme(scheme)).To(Succeed())
	pip := &network.PublicIPAddress{ObjectMeta: metav1.ObjectMeta{Name: "pip", Namespace: "default", UID: "pip-uid", Annotations: map[string]string{annotations.CreateOnce: "true"}}}
	c := kubeclient.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(pip).WithObjects(pip).Build())
	g.Expect(c.Get(ctx, client.ObjectKeyFromObject(pip), pip)).To(Succeed())
	instance := &azureDeploymentReconcilerInstance{Obj: pip, ARMOwnedResourceReconcilerCommon: reconcilers.ARMOwnedResourceReconcilerCommon{ReconcilerCommon: reconcilers.ReconcilerCommon{KubeClient: c}}}
	writeCtx, err := instance.reserveCreateOnce(ctx)
	g.Expect(err).NotTo(HaveOccurred())
	var writes atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			writes.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"code":"ServiceUnavailable","message":"ambiguous write"}}`))
	}))
	defer server.Close()
	cfg := cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{cloud.ResourceManager: {Endpoint: server.URL, Audience: cloud.AzurePublic.Services[cloud.ResourceManager].Audience}}}
	armClient, err := genericarmclient.NewGenericClient(cfg, creds.MockTokenCredential{}, &genericarmclient.GenericClientOptions{HTTPClient: server.Client(), Metrics: asometrics.NewARMClientMetrics()})
	g.Expect(err).NotTo(HaveOccurred())
	_, err = armClient.BeginCreateOrUpdateByID(writeCtx, "/subscriptions/sub/resourceGroups/rg/providers/Microsoft.Network/publicIPAddresses/pip", "2024-03-01", map[string]any{"location": "eastus"})
	g.Expect(err).To(HaveOccurred())
	g.Expect(writes.Load()).To(Equal(int32(1)), "an ambiguous response must not cause an SDK retry")
	g.Expect(instance.createOnceReserved()).To(BeTrue())
}

func TestCreateOnceMissingResourceNeverSubmitsReplacement(t *testing.T) {
	t.Parallel()
	g := NewGomegaWithT(t)
	ctx := context.Background()
	scheme := runtime.NewScheme()
	g.Expect(network.AddToScheme(scheme)).To(Succeed())
	pip := &network.PublicIPAddress{ObjectMeta: metav1.ObjectMeta{Name: "pip", Namespace: "default", UID: "pip-uid", Annotations: map[string]string{annotations.CreateOnceAttempt: "pip-uid"}}}
	genruntime.SetResourceID(pip, "/subscriptions/sub/resourceGroups/rg/providers/Microsoft.Network/publicIPAddresses/pip")
	c := kubeclient.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithObjects(pip).Build())
	var reads, writes atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			reads.Add(1)
		} else {
			writes.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":"ResourceNotFound","message":"resource no longer exists"}}`))
	}))
	defer server.Close()
	cfg := cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{cloud.ResourceManager: {Endpoint: server.URL, Audience: cloud.AzurePublic.Services[cloud.ResourceManager].Audience}}}
	armClient, err := genericarmclient.NewGenericClient(cfg, creds.MockTokenCredential{}, &genericarmclient.GenericClientOptions{HTTPClient: server.Client(), Metrics: asometrics.NewARMClientMetrics()})
	g.Expect(err).NotTo(HaveOccurred())
	for range 3 {
		// Each instance models a fresh reconcile or controller restart.
		instance := &azureDeploymentReconcilerInstance{Obj: pip.DeepCopy(), ARMConnection: &fakeConnection{armClient: armClient}, ARMOwnedResourceReconcilerCommon: reconcilers.ARMOwnedResourceReconcilerCommon{ResourceResolver: resolver.NewResolver(c)}}
		action, execute, err := instance.DetermineCreateOrUpdateAction()
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(action).To(Equal(CreateOrUpdateActionObserveCreateOnce))
		_, err = execute(ctx)
		conditionError, ok := conditions.AsReadyConditionImpactingError(err)
		g.Expect(ok).To(BeTrue())
		g.Expect(conditionError.Reason).To(Equal(conditions.ReasonAzureResourceNotFound.Name))
	}
	g.Expect(reads.Load()).To(Equal(int32(3)))
	g.Expect(writes.Load()).To(BeZero())
}
