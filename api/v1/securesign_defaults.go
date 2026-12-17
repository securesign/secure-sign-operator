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

	s.setDefaultTufBindings()
	s.Spec.Tuf.setBindingDefaults()
}

func (s *Securesign) setDefaultTufBindings() {
	tuf := &s.Spec.Tuf
	sibling := TrustRootBinding{ServiceReference: ServiceReference{Ref: &ServiceReferenceRef{Name: s.Name, Namespace: s.Namespace}}}
	if len(tuf.Rekor) == 0 {
		tuf.Rekor = []TrustRootBinding{sibling}
	}
	if len(tuf.Ctlog) == 0 {
		tuf.Ctlog = []TrustRootBinding{sibling}
	}
	if len(tuf.Fulcio) == 0 {
		tuf.Fulcio = []TrustRootBindingWithOIDC{{TrustRootBinding: sibling}}
	}
	if s.Spec.TimestampAuthority != nil && len(tuf.Tsa) == 0 {
		tuf.Tsa = []TrustRootBinding{sibling}
	}
	s.ReplaceLegacyTufAutodiscovery()
}

// ReplaceLegacyTufAutodiscovery fills in sibling references on bindings that use
// the legacy autodiscovery syntax, including in new Securesign manifests.
// Alpha conversion calls this directly to respect its explicit key selection.
//
// A single empty binding or the CTlog prefix-only URL enabled autodiscovery.
//
//	spec:
//	  tuf:
//	    rekor: [{}]
//	    ctlog:
//	      - url: "///trusted-artifact-signer"
//
// Both bindings now point at the sibling service using the Securesign name and
// namespace. On upgrade, SetLegacyTufBindings keeps the published target names
// rekor.pub and ctfe.pub for matching legacy bindings.
func (s *Securesign) ReplaceLegacyTufAutodiscovery() {
	tuf := &s.Spec.Tuf
	sibling := &ServiceReferenceRef{Name: s.Name, Namespace: s.Namespace}
	bind := func(b *TrustRootBinding, defaultURL string) {
		if b.Ref == nil && b.SecretRef == nil && (b.URL == "" || b.URL == defaultURL) {
			b.ServiceReference = ServiceReference{Ref: sibling}
		}
	}
	if len(tuf.Rekor) == 1 {
		bind(&tuf.Rekor[0], "")
	}
	if len(tuf.Ctlog) == 1 {
		bind(&tuf.Ctlog[0], "///trusted-artifact-signer")
	}
	if len(tuf.Fulcio) == 1 {
		bind(&tuf.Fulcio[0].TrustRootBinding, "")
	}
	if s.Spec.TimestampAuthority != nil && len(tuf.Tsa) == 1 {
		bind(&tuf.Tsa[0], "")
	}
}

// SetLegacyTufBindings assigns the published filenames on the first upgrade of
// unnamed sibling bindings from 1.5.x, including those in a sparse manifest.
// A Securesign can also have an explicit binding with no targetName.
//
//	spec:
//	  tuf:
//	    rekor:
//	      - ref:
//	          name: prod
//	          namespace: tas
//
// If this matches an unnamed 1.5.x Rekor binding, it gets rekor.pub.
// For a new binding or a cleared targetName, SetDefaults derives rekor-prod.pub.
func (s *Securesign) SetLegacyTufBindings(previous *Securesign) {
	if previous != nil {
		old := previous.DeepCopy()
		old.setDefaultTufBindings()
		s.setDefaultTufBindings()
		s.Spec.Tuf.setLegacyTargetNames(&old.Spec.Tuf)
	}
}
