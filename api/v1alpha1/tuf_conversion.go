package v1alpha1

import (
	"slices"

	rhtasv1 "github.com/securesign/operator/api/v1"
	utilconversion "github.com/securesign/operator/internal/conversion"
	apiconversion "k8s.io/apimachinery/pkg/conversion"
	"sigs.k8s.io/controller-runtime/pkg/conversion"
)

func Convert_v1alpha1_TufStatus_To_v1_TufStatus(in *TufStatus, out *rhtasv1.TufStatus, s apiconversion.Scope) error {
	if err := autoConvert_v1alpha1_TufStatus_To_v1_TufStatus(in, out, s); err != nil {
		return err
	}
	out.URL = in.Url
	return nil
}

func Convert_v1_TufStatus_To_v1alpha1_TufStatus(in *rhtasv1.TufStatus, out *TufStatus, s apiconversion.Scope) error {
	if err := autoConvert_v1_TufStatus_To_v1alpha1_TufStatus(in, out, s); err != nil {
		return err
	}
	out.Url = in.URL
	return nil
}

func (src *Tuf) ConvertTo(dstRaw conversion.Hub) error {
	dst := dstRaw.(*rhtasv1.Tuf)
	if err := Convert_v1alpha1_Tuf_To_v1_Tuf(src, dst, nil); err != nil {
		return err
	}
	restored := &rhtasv1.Tuf{}
	if ok, err := utilconversion.UnmarshalData(src, restored); err != nil || !ok {
		return err
	}
	dst.Spec.ImagePullSecrets = restored.Spec.ImagePullSecrets
	dst.Spec.TrustedCA = restored.Spec.TrustedCA
	dst.Spec.Ingress.Annotations = restored.Spec.Ingress.Annotations

	dst.Spec.Rekor = restoreBindings(dst.Spec.Rekor, restored.Spec.Rekor)
	// v1alpha1 inject prefix into URL - we need to restore empty URL to allow ref resolution
	if i := slices.IndexFunc(dst.Spec.Ctlog, func(b rhtasv1.TrustRootBinding) bool { return b.TargetName == rhtasv1.TufKeyCTFE }); i >= 0 {
		if j := slices.IndexFunc(restored.Spec.Ctlog, func(b rhtasv1.TrustRootBinding) bool { return b.TargetName == rhtasv1.TufKeyCTFE }); j >= 0 &&
			restored.Spec.Ctlog[j].URL == "" && dst.Spec.Ctlog[i].URL == "///trusted-artifact-signer" { //nolint:goconst
			dst.Spec.Ctlog[i].URL = ""
		}
	}
	// Note: v1alpha1 has static prefix binding (https://github.com/securesign/operator/blob/main/api/v1alpha1/common.go#L91)
	// Users don't expect autoloading in v1alpha1, so we preserve the static prefix-based URL.
	// CTlog instance can have a different name than the Tuf resource, so we don't auto-set Ref here.
	dst.Spec.Ctlog = restoreBindings(dst.Spec.Ctlog, restored.Spec.Ctlog)
	dst.Spec.Fulcio = restoreBindingsWithOIDC(dst.Spec.Fulcio, restored.Spec.Fulcio)
	if dst.Spec.Tsa != nil && restored.Spec.Tsa != nil {
		restoredTsa := restoreBindings(*dst.Spec.Tsa, *restored.Spec.Tsa)
		dst.Spec.Tsa = &restoredTsa
	}

	dst.Spec.PodExtensions = restored.Spec.PodExtensions
	dst.Status.TrustRoot = restored.Status.TrustRoot
	return nil
}

// restoreBindings merges annotation bindings into spoke-derived bindings by TargetName.
// Spoke conversion produces a legacy-named binding (URL/SecretRef); a matching restored
// entry contributes Ref (only when URL=="" && SecretRef==nil) and ValidFor.
// Differently named restored keys are kept as-is — TargetName is immutable and must
// not be merged onto a differently named spoke binding. Output follows restored order.
func restoreBindings(bindings, restored []rhtasv1.TrustRootBinding) []rhtasv1.TrustRootBinding {
	if len(restored) == 0 {
		return bindings
	}
	if len(bindings) == 0 {
		return restored
	}

	out := make([]rhtasv1.TrustRootBinding, 0, len(restored)+len(bindings))
	spokeByName := make(map[string]rhtasv1.TrustRootBinding, len(bindings))
	for _, b := range bindings {
		spokeByName[b.TargetName] = b
	}
	for _, r := range restored {
		if spoke, ok := spokeByName[r.TargetName]; ok {
			out = append(out, restoreBinding(spoke, r))
		} else {
			out = append(out, r)
		}
	}
	return out
}

func restoreBinding(spoke, restored rhtasv1.TrustRootBinding) rhtasv1.TrustRootBinding {
	if spoke.URL == "" && spoke.SecretRef == nil {
		spoke.Ref = restored.Ref
	}
	spoke.ValidFor = restored.ValidFor.DeepCopy()
	return spoke
}

func restoreBindingWithOIDC(spoke, restored rhtasv1.TrustRootBindingWithOIDC) rhtasv1.TrustRootBindingWithOIDC {
	if spoke.URL == "" && spoke.SecretRef == nil {
		spoke.Ref = restored.Ref
	}
	spoke.ValidFor = restored.ValidFor.DeepCopy()
	if len(spoke.OIDCIssuers) == 0 {
		spoke.OIDCIssuers = restored.OIDCIssuers
	}
	return spoke
}

func restoreBindingsWithOIDC(bindings, restored []rhtasv1.TrustRootBindingWithOIDC) []rhtasv1.TrustRootBindingWithOIDC {
	if len(restored) == 0 {
		return bindings
	}
	if len(bindings) == 0 {
		return restored
	}

	out := make([]rhtasv1.TrustRootBindingWithOIDC, 0, len(restored)+len(bindings))
	spokeByName := make(map[string]rhtasv1.TrustRootBindingWithOIDC, len(bindings))
	for _, b := range bindings {
		spokeByName[b.TargetName] = b
	}
	for _, r := range restored {
		if spoke, ok := spokeByName[r.TargetName]; ok {
			out = append(out, restoreBindingWithOIDC(spoke, r))
		} else {
			out = append(out, r)
		}
	}
	return out
}

func (dst *Tuf) ConvertFrom(srcRaw conversion.Hub) error {
	src := srcRaw.(*rhtasv1.Tuf)
	if err := Convert_v1_Tuf_To_v1alpha1_Tuf(src, dst, nil); err != nil {
		return err
	}
	return utilconversion.MarshalData(src, dst)
}

func Convert_v1alpha1_TufSpec_To_v1_TufSpec(in *TufSpec, out *rhtasv1.TufSpec, s apiconversion.Scope) error {
	if err := autoConvert_v1alpha1_TufSpec_To_v1_TufSpec(in, out, s); err != nil {
		return err
	}
	if err := Convert_v1alpha1_ExternalAccess_To_v1_Ingress(&in.ExternalAccess, &out.Ingress, s); err != nil {
		return err
	}

	// secretRefs is keyed by TufKey name so it doubles as the "was this component
	// present in Keys at all" signal. A present-with-nil-SecretRef entry still
	// registers a (nil-valued) map key, distinct from the name being absent.
	secretRefs := make(map[string]*rhtasv1.SecretKeySelector, len(in.Keys))
	for _, key := range in.Keys {
		secretRefs[key.Name] = convertSecretKeySelectorTo(key.SecretRef)
	}

	rekorURL, err := buildURL(in.Rekor.Address, in.Rekor.Port, "")
	if err != nil {
		return err
	}
	out.Rekor = []rhtasv1.TrustRootBinding{{
		ServiceReference: rhtasv1.ServiceReference{URL: rekorURL},
		SecretRef:        secretRefs[rhtasv1.TufKeyRekor],
		TargetName:       rhtasv1.TufKeyRekor,
	}}

	ctlogURL, err := buildURL(in.Ctlog.Address, in.Ctlog.Port, in.Ctlog.Prefix)
	if err != nil {
		return err
	}
	out.Ctlog = []rhtasv1.TrustRootBinding{{
		ServiceReference: rhtasv1.ServiceReference{URL: ctlogURL},
		SecretRef:        secretRefs[rhtasv1.TufKeyCTFE],
		TargetName:       rhtasv1.TufKeyCTFE,
	}}

	fulcioURL, err := buildURL(in.Fulcio.Address, in.Fulcio.Port, "")
	if err != nil {
		return err
	}
	out.Fulcio = []rhtasv1.TrustRootBindingWithOIDC{{
		TrustRootBinding: rhtasv1.TrustRootBinding{
			ServiceReference: rhtasv1.ServiceReference{URL: fulcioURL},
			SecretRef:        secretRefs[rhtasv1.TufKeyFulcio],
			TargetName:       rhtasv1.TufKeyFulcio,
		},
	}}

	// TSA is only included in the trust root if tsa.certchain.pem appears in Keys at
	// all. A hand-authored v1alpha1 Tuf CR that dropped it from Keys is how
	// "excluded" is expressed in v1alpha1 terms.
	if tsaSecretRef, tsaConfigured := secretRefs[rhtasv1.TufKeyTSA]; tsaConfigured {
		tsaURL, err := buildURL(in.Tsa.Address, in.Tsa.Port, "")
		if err != nil {
			return err
		}
		out.Tsa = &[]rhtasv1.TrustRootBinding{{
			ServiceReference: rhtasv1.ServiceReference{URL: tsaURL},
			SecretRef:        tsaSecretRef,
			TargetName:       rhtasv1.TufKeyTSA,
		}}
	} else {
		out.Tsa = nil
	}

	return nil
}

func Convert_v1_TufSpec_To_v1alpha1_TufSpec(in *rhtasv1.TufSpec, out *TufSpec, s apiconversion.Scope) error {
	if err := autoConvert_v1_TufSpec_To_v1alpha1_TufSpec(in, out, s); err != nil {
		return err
	}
	if err := Convert_v1_Ingress_To_v1alpha1_ExternalAccess(&in.Ingress, &out.ExternalAccess, s); err != nil {
		return err
	}

	keys := make([]TufKey, 0, 4)

	// v1alpha1 has a single slot per component. Populate it only from the
	// legacy-named binding; differently named keys stay annotation-only.
	if i := slices.IndexFunc(in.Rekor, func(b rhtasv1.TrustRootBinding) bool { return b.TargetName == rhtasv1.TufKeyRekor }); i >= 0 {
		if err := serviceReferenceToAddressPort(&in.Rekor[i].ServiceReference, &out.Rekor.Address, &out.Rekor.Port); err != nil {
			return err
		}
		keys = append(keys, TufKey{Name: rhtasv1.TufKeyRekor, SecretRef: convertSecretKeySelectorFrom(in.Rekor[i].SecretRef)})
	} else {
		keys = append(keys, TufKey{Name: rhtasv1.TufKeyRekor})
	}

	if i := slices.IndexFunc(in.Ctlog, func(b rhtasv1.TrustRootBinding) bool { return b.TargetName == rhtasv1.TufKeyCTFE }); i >= 0 {
		if in.Ctlog[i].URL != "" {
			base, prefix, err := splitURLPath(in.Ctlog[i].URL)
			if err != nil {
				return err
			}
			if prefix != "" {
				out.Ctlog.Prefix = prefix
			}
			ref := rhtasv1.ServiceReference{URL: base}
			if err := serviceReferenceToAddressPort(&ref, &out.Ctlog.Address, &out.Ctlog.Port); err != nil {
				return err
			}
		}
		keys = append(keys, TufKey{Name: rhtasv1.TufKeyCTFE, SecretRef: convertSecretKeySelectorFrom(in.Ctlog[i].SecretRef)})
	} else {
		keys = append(keys, TufKey{Name: rhtasv1.TufKeyCTFE})
	}

	if i := slices.IndexFunc(in.Fulcio, func(b rhtasv1.TrustRootBindingWithOIDC) bool { return b.TargetName == rhtasv1.TufKeyFulcio }); i >= 0 {
		if err := serviceReferenceToAddressPort(&in.Fulcio[i].ServiceReference, &out.Fulcio.Address, &out.Fulcio.Port); err != nil {
			return err
		}
		keys = append(keys, TufKey{Name: rhtasv1.TufKeyFulcio, SecretRef: convertSecretKeySelectorFrom(in.Fulcio[i].SecretRef)})
	} else {
		keys = append(keys, TufKey{Name: rhtasv1.TufKeyFulcio})
	}

	if in.Tsa != nil {
		if i := slices.IndexFunc(*in.Tsa, func(b rhtasv1.TrustRootBinding) bool { return b.TargetName == rhtasv1.TufKeyTSA }); i >= 0 {
			if err := serviceReferenceToAddressPort(&(*in.Tsa)[i].ServiceReference, &out.Tsa.Address, &out.Tsa.Port); err != nil {
				return err
			}
			keys = append(keys, TufKey{Name: rhtasv1.TufKeyTSA, SecretRef: convertSecretKeySelectorFrom((*in.Tsa)[i].SecretRef)})
		} else if len(*in.Tsa) > 0 {
			// Custom-named TSA only: keep the Keys entry so spoke→hub restore
			// can reattach the annotation bindings.
			keys = append(keys, TufKey{Name: rhtasv1.TufKeyTSA})
		}
	}
	// else: TSA excluded

	out.Keys = keys
	return nil
}

func convertSecretKeySelectorTo(in *SecretKeySelector) *rhtasv1.SecretKeySelector {
	if in == nil {
		return nil
	}
	return &rhtasv1.SecretKeySelector{
		LocalObjectReference: rhtasv1.LocalObjectReference{Name: in.Name},
		Key:                  in.Key,
	}
}

func convertSecretKeySelectorFrom(in *rhtasv1.SecretKeySelector) *SecretKeySelector {
	if in == nil {
		return nil
	}
	return &SecretKeySelector{
		LocalObjectReference: LocalObjectReference{Name: in.Name},
		Key:                  in.Key,
	}
}

func Convert_v1alpha1_TufPvc_To_v1_Pvc(in *TufPvc, out *rhtasv1.Pvc, s apiconversion.Scope) error {
	pvc := Pvc(*in)
	return Convert_v1alpha1_Pvc_To_v1_Pvc(&pvc, out, s)
}

func Convert_v1_Pvc_To_v1alpha1_TufPvc(in *rhtasv1.Pvc, out *TufPvc, s apiconversion.Scope) error {
	var pvc Pvc
	if err := Convert_v1_Pvc_To_v1alpha1_Pvc(in, &pvc, s); err != nil {
		return err
	}
	*out = TufPvc(pvc)
	return nil
}
