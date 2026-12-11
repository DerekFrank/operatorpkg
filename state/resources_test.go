/*
Copyright The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package state

import (
	ginkgo "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/awslabs/operatorpkg/state/internal/statetest"
)

func resources(kv ...string) corev1.ResourceList {
	r := corev1.ResourceList{}
	for i := 0; i < len(kv); i += 2 {
		r[corev1.ResourceName(kv[i])] = resource.MustParse(kv[i+1])
	}
	return r
}

var _ = ginkgo.Describe("Resources", func() {
	ginkgo.It("should keep the laws", func() {
		for _, base := range []corev1.ResourceList{nil, resources("cpu", "1", "memory", "1Gi")} {
			statetest.ExpectContribution(ginkgo.GinkgoT(), base, Resources(resources("cpu", "2")), Resources(resources("cpu", "500m", "pods", "3")))
			statetest.ExpectContribution(ginkgo.GinkgoT(), base, Resources(resources("memory", "1Gi")), nil)
		}
		Expect(Resources(resources("cpu", "1")).Covers(nil)).To(BeTrue(), "resources that add cover a hold")
		Expect(Resources(nil).Covers(Resources(resources("cpu", "1")))).To(BeFalse(), "no resources covered a hold")
	})
	ginkgo.It("should drop what it sums to zero, and leave the field it gets intact", func() {
		f := resources("cpu", "2", "memory", "1Gi")
		Expect(Resources(nil).Update(f, Resources(resources("cpu", "2", "memory", "1Gi")))).To(BeNil(), "the last contribution leaving")
		got := Resources(resources("cpu", "1")).Update(f, Resources(resources("cpu", "2")))
		Expect(Resources(got).Equal(Resources(resources("cpu", "1", "memory", "1Gi")))).To(BeTrue(), "got %v", got)
		Expect(got).To(HaveLen(2))
		Expect(Resources(f).Equal(Resources(resources("cpu", "2", "memory", "1Gi")))).To(BeTrue(), "the field Update got")
	})
	ginkgo.It("should return the field itself for an equal contribution in another form", func() {
		f := resources("cpu", "1")
		got := Resources(resources("cpu", "1")).Update(f, Resources(resources("cpu", "1000m")))
		got["marker"] = resource.Quantity{}
		Expect(f).To(HaveKey(corev1.ResourceName("marker")), "returned a copy of the field")
	})
})
