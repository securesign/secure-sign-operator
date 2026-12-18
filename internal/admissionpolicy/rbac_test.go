package admissionpolicy

import (
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/gomega"
	rbacv1 "k8s.io/api/rbac/v1"
	"sigs.k8s.io/yaml"
)

// The kubebuilder RBAC markers cannot reference Names(), so the generated role is
// checked against it instead.
func TestRoleCoversManagedObjects(t *testing.T) {
	g := NewWithT(t)

	raw, err := os.ReadFile(filepath.Join("..", "..", "config", "rbac", "role.yaml"))
	g.Expect(err).ToNot(HaveOccurred())
	role := &rbacv1.ClusterRole{}
	g.Expect(yaml.Unmarshal(raw, role)).To(Succeed())

	var patchNames, crdNames []string
	for _, r := range role.Rules {
		switch {
		case len(r.APIGroups) == 1 && r.APIGroups[0] == "admissionregistration.k8s.io" && len(r.ResourceNames) > 0:
			g.Expect(r.Verbs).To(ConsistOf("patch"))
			patchNames = r.ResourceNames
		case len(r.APIGroups) == 1 && r.APIGroups[0] == "apiextensions.k8s.io" && len(r.ResourceNames) > 0:
			crdNames = r.ResourceNames
		}
	}

	wantCRDs := make([]string, 0, len(policies))
	for _, p := range policies {
		wantCRDs = append(wantCRDs, p.crdName())
	}
	g.Expect(patchNames).To(ConsistOf(Names()))
	g.Expect(crdNames).To(ConsistOf(wantCRDs))
}
