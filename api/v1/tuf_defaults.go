package v1

import (
	"strings"
	"time"

	k8sresource "k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"
)

const targetNameFormat = time.DateOnly + "t1504z"

// setLegacyTargetNames preserves the legacy target names of unchanged bindings.
func (s *TufSpec) setLegacyTargetNames(previous *TufSpec) {
	if i := legacyBindingIndex(s.Ctlog, previous.Ctlog); i >= 0 {
		s.Ctlog[i].TargetName = TufKeyCTFE
	}
	if i := legacyBindingIndex(s.Fulcio, previous.Fulcio); i >= 0 {
		s.Fulcio[i].TargetName = TufKeyFulcio
	}
	if i := legacyBindingIndex(s.Rekor, previous.Rekor); i >= 0 {
		s.Rekor[i].TargetName = TufKeyRekor
	}
	if i := legacyBindingIndex(s.Tsa, previous.Tsa); i >= 0 {
		s.Tsa[i].TargetName = TufKeyTSA
	}
}

// legacyBindingIndex matches an unnamed binding by its service and Secret reference.
func legacyBindingIndex[B interface{ GetTrustRootBinding() TrustRootBinding }](bindings, previous []B) int {
	if len(previous) != 1 {
		return -1
	}
	old := previous[0].GetTrustRootBinding()
	// Bindings stored by 1.5.x had no targetName. Clearing a stored name uses the normal default.
	if old.TargetName != "" {
		return -1
	}

	match := -1
	for i, binding := range bindings {
		incoming := binding.GetTrustRootBinding()
		if incoming.TargetName == "" && incoming.URL == old.URL &&
			ptr.Equal(incoming.Ref, old.Ref) && ptr.Equal(incoming.SecretRef, old.SecretRef) {
			if match >= 0 {
				return -1
			}
			match = i
		}
	}
	return match
}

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

	s.setBindingDefaults()
}

func (s *TufSpec) setBindingDefaults() {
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
			s.TargetName = injectSuffix(s.TargetName, s.ValidFor.Start.Format(targetNameFormat))
		}
	default:
		if s.ValidFor != nil && s.ValidFor.Start != nil {
			s.TargetName = injectSuffix(componentKey, s.ValidFor.Start.Format(targetNameFormat))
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
