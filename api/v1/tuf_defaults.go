package v1

import (
	k8sresource "k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"
)

func (s *TufSpec) SetDefaults() {
	s.PodRequirements.SetDefaults()
	s.PodExtensions.SetDefaults()
	s.Ingress.SetDefaults()
	setDefault(&s.Port, int32(80))
	if s.RootKeySecretRef == nil {
		s.RootKeySecretRef = &LocalObjectReference{Name: "tuf-root-keys"}
	}
	if s.Pvc.Size == nil {
		s.Pvc.Size = ptr.To(k8sresource.MustParse("100Mi"))
	}
	s.Pvc.SetDefaults()

	for i := range s.Ctlog {
		s.Ctlog[i].SetDefaults(TufKeyCTFE)
	}
	for i := range s.Fulcio {
		s.Fulcio[i].SetDefaults(TufKeyFulcio)
	}
	for i := range s.Rekor {
		s.Rekor[i].SetDefaults(TufKeyRekor)
	}

	if s.Tsa != nil {
		for i := range *s.Tsa {
			(*s.Tsa)[i].SetDefaults(TufKeyTSA)
		}
	}
}

func (s *TrustRootBinding) SetDefaults(componentKey string) {
	if s.TargetName == "" {
		s.TargetName = componentKey
	}
}

func (c *Components) SetDefaults() {
	for i := range c.Ctlog {
		c.Ctlog[i].SetDefaults(TufKeyCTFE)
	}
	for i := range c.Fulcio {
		c.Fulcio[i].SetDefaults(TufKeyFulcio)
	}
	for i := range c.Rekor {
		c.Rekor[i].SetDefaults(TufKeyRekor)
	}
	for i := range c.Tsa {
		c.Tsa[i].SetDefaults(TufKeyTSA)
	}
}
