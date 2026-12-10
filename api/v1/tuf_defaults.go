package v1

import (
	"strings"
	"time"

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

	for i := range s.Tsa {
		s.Tsa[i].SetDefaults(TufKeyTSA)
	}
}

func (s *TrustRootBinding) SetDefaults(componentKey string) {
	injectSuffix := func(name, suffix string) string {
		i := strings.LastIndex(name, ".")
		if i == -1 {
			return name + "-" + suffix
		}
		return name[:i] + "-" + suffix + name[i:]
	}
	switch {
	case s.TargetName != "":
		return
	case s.Ref != nil && s.Ref.Name != "":
		s.TargetName = injectSuffix(componentKey, s.Ref.Name)
		if s.ValidFor != nil && s.ValidFor.Start != nil {
			s.TargetName = injectSuffix(s.TargetName, s.ValidFor.Start.Format(time.DateOnly))
		}
	default:
		if s.ValidFor != nil && s.ValidFor.Start != nil {
			s.TargetName = injectSuffix(componentKey, s.ValidFor.Start.Format(time.DateOnly))
		} else {
			s.TargetName = componentKey
		}
	}
}

func (c *TrustRootSnapshot) SetDefaults() {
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
