package v1

import "reflect"

func (s *Securesign) SetDefaults() {
	// keep securesign minimal - component defaults are handled by sub-resource webhooks
	// exception: irreversible fields defaulted to true must be defaulted here so
	// CEL transition rules fire at the Securesign level, not only on the child resource
	s.Spec.Ctlog.SetDefaults()
	s.Spec.Rekor.Attestations.SetDefaults()
	s.Spec.Rekor.BackFillRedis.SetDefaults()

	// bind all services together if created by Securesign umbrella
	if s.Spec.Ctlog.Trillian.URL == "" && s.Spec.Ctlog.Trillian.Ref == nil {
		s.Spec.Ctlog.Trillian.Ref = &ServiceReferenceRef{
			Name:      s.Name,
			Namespace: s.Namespace,
		}
	}
	if s.Spec.Ctlog.Fulcio.URL == "" && s.Spec.Ctlog.Fulcio.Ref == nil {
		s.Spec.Ctlog.Fulcio.Ref = &ServiceReferenceRef{
			Name:      s.Name,
			Namespace: s.Namespace,
		}
	}
	if s.Spec.Rekor.Trillian.URL == "" && s.Spec.Rekor.Trillian.Ref == nil {
		s.Spec.Rekor.Trillian.Ref = &ServiceReferenceRef{
			Name:      s.Name,
			Namespace: s.Namespace,
		}
	}
	if s.Spec.Fulcio.Ctlog.URL == "" && s.Spec.Fulcio.Ctlog.Ref == nil {
		s.Spec.Fulcio.Ctlog.Ref = &ServiceReferenceRef{
			Name:      s.Name,
			Namespace: s.Namespace,
		}
	}

	s.setDefaultTufBindings()
	s.setLegacyTufBindings()
	// set defaults on tuf bindings - the TargetName compute date so it have to be defaulted right away
	for i := range s.Spec.Tuf.Rekor {
		s.Spec.Tuf.Rekor[i].SetDefaults(TufKeyRekor)
	}
	for i := range s.Spec.Tuf.Fulcio {
		s.Spec.Tuf.Fulcio[i].SetDefaults(TufKeyFulcio)
	}
	for i := range s.Spec.Tuf.Ctlog {
		s.Spec.Tuf.Ctlog[i].SetDefaults(TufKeyCTFE)
	}
	for i := range s.Spec.Tuf.Tsa {
		s.Spec.Tuf.Tsa[i].SetDefaults(TufKeyTSA)
	}
}

// SetDefaultTufBindings sets sibling service refs for empty TUF bindings.
func (s *Securesign) setDefaultTufBindings() {
	siblingRef := &ServiceReferenceRef{Name: s.Name, Namespace: s.Namespace}
	if len(s.Spec.Tuf.Rekor) == 0 {
		s.Spec.Tuf.Rekor = []TrustRootBinding{{ServiceReference: ServiceReference{Ref: siblingRef}}}
	}
	if len(s.Spec.Tuf.Fulcio) == 0 {
		s.Spec.Tuf.Fulcio = []TrustRootBindingWithOIDC{{TrustRootBinding: TrustRootBinding{ServiceReference: ServiceReference{Ref: siblingRef}}}}
	}
	if len(s.Spec.Tuf.Ctlog) == 0 {
		s.Spec.Tuf.Ctlog = []TrustRootBinding{{ServiceReference: ServiceReference{Ref: siblingRef}}}
	}

	if s.Spec.TimestampAuthority != nil && len(s.Spec.Tuf.Tsa) == 0 {
		s.Spec.Tuf.Tsa = []TrustRootBinding{{ServiceReference: ServiceReference{Ref: siblingRef}}}
	}
}

func (s *Securesign) setLegacyTufBindings() {
	siblingRef := &ServiceReferenceRef{Name: s.Name, Namespace: s.Namespace}
	tuf := &s.Spec.Tuf

	// TrustRootBinding{} means:
	// - no service reference
	// - no target name
	// no secret reference
	// this way the legacy autodiscover feature was invoked -> replace with sibling reference and set legacy target name
	if len(tuf.Rekor) == 1 && tuf.Rekor[0] == (TrustRootBinding{}) {
		tuf.Rekor = []TrustRootBinding{{ServiceReference: ServiceReference{Ref: siblingRef}, TargetName: TufKeyRekor}}
	}
	if (len(tuf.Fulcio) == 1 && reflect.DeepEqual(tuf.Fulcio[0], TrustRootBindingWithOIDC{})) {
		tuf.Fulcio = []TrustRootBindingWithOIDC{{TrustRootBinding: TrustRootBinding{ServiceReference: ServiceReference{Ref: siblingRef}, TargetName: TufKeyFulcio}}}
	}
	if len(tuf.Ctlog) == 1 && (tuf.Ctlog[0] == (TrustRootBinding{ServiceReference: ServiceReference{URL: "///trusted-artifact-signer"}}) || tuf.Ctlog[0] == (TrustRootBinding{})) {
		tuf.Ctlog = []TrustRootBinding{{ServiceReference: ServiceReference{Ref: siblingRef}, TargetName: TufKeyCTFE}}
	}

	if s.Spec.TimestampAuthority != nil && len(tuf.Tsa) == 1 && tuf.Tsa[0] == (TrustRootBinding{}) {
		tuf.Tsa = []TrustRootBinding{{ServiceReference: ServiceReference{Ref: siblingRef}, TargetName: TufKeyTSA}}
	}
}
