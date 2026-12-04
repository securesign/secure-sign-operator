package v1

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
