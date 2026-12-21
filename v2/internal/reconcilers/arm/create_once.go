// Copyright (c) Microsoft Corporation.
// Licensed under the MIT License.

package arm

import (
	"context"
	"errors"
	"fmt"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/Azure/azure-service-operator/v2/pkg/common/annotations"
	"github.com/Azure/azure-service-operator/v2/pkg/genruntime"
)

// Sentinel errors
var (
	ErrCreateOnceAttemptReserved = errors.New("initial ARM write already reserved; automatic retry or replacement is prohibited")
	ErrCreateOnceIdentityMissing = errors.New("create-once requires a persisted Kubernetes resource UID")
)

func (r *azureDeploymentReconcilerInstance) createOnceReserved() bool {
	return r.Obj.GetAnnotations()[annotations.CreateOnceAttempt] != ""
}

// reserveCreateOnce commits the write intent with Kubernetes optimistic locking
// before issuing any ARM write. A concurrent reconciler with the old resource
// version cannot reserve a second attempt. A crash or ambiguous response fails
// closed: later reconciliation observes, and never repeats the PUT.
func (r *azureDeploymentReconcilerInstance) reserveCreateOnce(ctx context.Context) (context.Context, error) {
	if r.createOnceReserved() {
		return nil, ErrCreateOnceAttemptReserved
	}
	if r.Obj.GetAnnotations()[annotations.CreateOnce] != "true" {
		return ctx, nil
	}
	if r.Obj.GetUID() == "" {
		return nil, ErrCreateOnceIdentityMissing
	}
	genruntime.AddAnnotation(r.Obj, annotations.CreateOnceAttempt, string(r.Obj.GetUID()))
	if err := r.KubeClient.Update(ctx, r.Obj); err != nil {
		return nil, fmt.Errorf("reserving initial ARM write: %w", err)
	}
	// The SDK must not repeat a PUT after an ambiguous response. Polling GETs
	// and normal DELETE operations retain their existing retry behavior.
	return policy.WithRetryOptions(ctx, policy.RetryOptions{MaxRetries: -1}), nil
}

func (r *azureDeploymentReconcilerInstance) observeCreateOnce(ctx context.Context) (ctrl.Result, error) {
	return ctrl.Result{}, r.handleCreateOrUpdateSuccess(ctx, WatchResource)
}
