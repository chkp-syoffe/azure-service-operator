// Copyright (c) Microsoft Corporation.
// Licensed under the MIT License.
package genruntime_test

import (
	"testing"

	. "github.com/onsi/gomega"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	network "github.com/Azure/azure-service-operator/v2/api/network/v1api20240301"
	"github.com/Azure/azure-service-operator/v2/pkg/common/annotations"
	"github.com/Azure/azure-service-operator/v2/pkg/genruntime"
)

func TestCreateOnceReservationCannotBeReset(t *testing.T) {
	t.Parallel()
	g := NewGomegaWithT(t)
	original := &network.PublicIPAddress{ObjectMeta: metav1.ObjectMeta{UID: "uid", Annotations: map[string]string{annotations.CreateOnceAttempt: "uid"}}}
	for _, replacement := range []string{"", "new"} {
		changed := original.DeepCopy()
		changed.Annotations[annotations.CreateOnceAttempt] = replacement
		_, err := genruntime.ValidateWriteOnceProperties(original, changed)
		g.Expect(err).To(MatchError(genruntime.ErrCreateOnceReservationImmutable))
	}
	_, err := genruntime.ValidateWriteOnceProperties(original, original.DeepCopy())
	g.Expect(err).NotTo(HaveOccurred())
	fresh := original.DeepCopy()
	fresh.Annotations = nil
	_, err = genruntime.ValidateWriteOnceProperties(fresh, original)
	g.Expect(err).NotTo(HaveOccurred())
}
