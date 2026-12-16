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

	restoreTufBindings(&src.Spec, &dst.Spec, &restored.Spec)

	dst.Spec.PodExtensions = restored.Spec.PodExtensions
	dst.Status.TrustRoot = restored.Status.TrustRoot
	return nil
}

func restoreTufBindings(src *TufSpec, dst, restored *rhtasv1.TufSpec) {
	// The CRD fills an omitted list with these four bare keys. On a round-trip,
	// use the saved bindings to resolve the ambiguity when the list matches.
	defaultKeys := slices.Equal(src.Keys, []TufKey{
		{Name: rhtasv1.TufKeyRekor},
		{Name: rhtasv1.TufKeyCTFE},
		{Name: rhtasv1.TufKeyFulcio},
		{Name: rhtasv1.TufKeyTSA},
	})
	defaultCtlog := src.Ctlog.Address == "" && src.Ctlog.Port == nil &&
		(src.Ctlog.Prefix == "" || src.Ctlog.Prefix == v1alpha1Prefix)
	dst.Rekor = restoreBindings(dst.Rekor, restored.Rekor, rhtasv1.TufKeyRekor, defaultKeys && src.Rekor == (RekorService{}), restoreBinding)
	dst.Ctlog = restoreBindings(dst.Ctlog, restored.Ctlog, rhtasv1.TufKeyCTFE, defaultKeys && defaultCtlog, restoreCtlogBinding)
	dst.Fulcio = restoreBindings(dst.Fulcio, restored.Fulcio, rhtasv1.TufKeyFulcio, defaultKeys && src.Fulcio == (FulcioService{}), restoreBindingWithOIDC)
	dst.Tsa = restoreBindings(dst.Tsa, restored.Tsa, rhtasv1.TufKeyTSA, defaultKeys && src.Tsa == (TsaService{}), restoreBinding)
}

// restoreBindings merges the single v1alpha1 slot for a component into the saved bindings.
// It preserves the order of saved bindings. An omitted legacy key removes its binding,
// and an explicit new key is appended.
func restoreBindings[B interface{ GetName() string }](legacy, saved []B, legacyName string, dropDefault bool, restore func(B, B) B) []B {
	var out []B
	idx := alphaBindingIndex(saved, legacyName)
	for i, binding := range saved {
		if i != idx {
			out = append(out, binding)
			continue
		}
		if len(legacy) > 0 {
			out = append(out, restore(legacy[0], binding))
		}
	}
	if idx < 0 && !dropDefault {
		out = append(out, legacy...)
	}
	return out
}

// A singleton stored by the previous v1 release has no targetName. It still
// occupies the same alpha slot when reading it and when merging an alpha edit.
func alphaBindingIndex[B interface{ GetName() string }](bindings []B, name string) int {
	if len(bindings) == 1 && bindings[0].GetName() == "" {
		return 0
	}
	return slices.IndexFunc(bindings, func(b B) bool { return b.GetName() == name })
}

func restoreBinding(spoke, restored rhtasv1.TrustRootBinding) rhtasv1.TrustRootBinding {
	if spoke.URL == "" && spoke.SecretRef == nil {
		spoke.Ref = restored.Ref
	}
	spoke.ValidFor = restored.ValidFor.DeepCopy()
	return spoke
}

func restoreCtlogBinding(spoke, restored rhtasv1.TrustRootBinding) rhtasv1.TrustRootBinding {
	// The v1alpha1 prefix default can produce a URL without a CTlog endpoint.
	if restored.URL == "" && spoke.URL == "///"+v1alpha1Prefix {
		spoke.URL = ""
	}
	return restoreBinding(spoke, restored)
}

func restoreBindingWithOIDC(spoke, restored rhtasv1.TrustRootBindingWithOIDC) rhtasv1.TrustRootBindingWithOIDC {
	spoke.TrustRootBinding = restoreBinding(spoke.TrustRootBinding, restored.TrustRootBinding)
	if len(spoke.OIDCIssuers) == 0 {
		spoke.OIDCIssuers = restored.OIDCIssuers
	}
	return spoke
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

	if ref, ok := secretRefs[rhtasv1.TufKeyRekor]; ok {
		rekorURL, err := buildURL(in.Rekor.Address, in.Rekor.Port, "")
		if err != nil {
			return err
		}
		out.Rekor = []rhtasv1.TrustRootBinding{{
			ServiceReference: rhtasv1.ServiceReference{URL: rekorURL},
			SecretRef:        ref,
			TargetName:       rhtasv1.TufKeyRekor,
		}}
	}

	if ref, ok := secretRefs[rhtasv1.TufKeyCTFE]; ok {
		ctlogURL, err := buildURL(in.Ctlog.Address, in.Ctlog.Port, in.Ctlog.Prefix)
		if err != nil {
			return err
		}
		out.Ctlog = []rhtasv1.TrustRootBinding{{
			ServiceReference: rhtasv1.ServiceReference{URL: ctlogURL},
			SecretRef:        ref,
			TargetName:       rhtasv1.TufKeyCTFE,
		}}
	}

	if ref, ok := secretRefs[rhtasv1.TufKeyFulcio]; ok {
		fulcioURL, err := buildURL(in.Fulcio.Address, in.Fulcio.Port, "")
		if err != nil {
			return err
		}
		out.Fulcio = []rhtasv1.TrustRootBindingWithOIDC{{
			TrustRootBinding: rhtasv1.TrustRootBinding{
				ServiceReference: rhtasv1.ServiceReference{URL: fulcioURL},
				SecretRef:        ref,
				TargetName:       rhtasv1.TufKeyFulcio,
			},
		}}
	}

	if ref, ok := secretRefs[rhtasv1.TufKeyTSA]; ok {
		tsaURL, err := buildURL(in.Tsa.Address, in.Tsa.Port, "")
		if err != nil {
			return err
		}
		out.Tsa = []rhtasv1.TrustRootBinding{{
			ServiceReference: rhtasv1.ServiceReference{URL: tsaURL},
			SecretRef:        ref,
			TargetName:       rhtasv1.TufKeyTSA,
		}}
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
	if i := alphaBindingIndex(in.Rekor, rhtasv1.TufKeyRekor); i >= 0 {
		if err := serviceReferenceToAddressPort(&in.Rekor[i].ServiceReference, &out.Rekor.Address, &out.Rekor.Port); err != nil {
			return err
		}
		keys = append(keys, TufKey{Name: rhtasv1.TufKeyRekor, SecretRef: convertSecretKeySelectorFrom(in.Rekor[i].SecretRef)})
	}

	if i := alphaBindingIndex(in.Ctlog, rhtasv1.TufKeyCTFE); i >= 0 {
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
	}

	if i := alphaBindingIndex(in.Fulcio, rhtasv1.TufKeyFulcio); i >= 0 {
		if err := serviceReferenceToAddressPort(&in.Fulcio[i].ServiceReference, &out.Fulcio.Address, &out.Fulcio.Port); err != nil {
			return err
		}
		keys = append(keys, TufKey{Name: rhtasv1.TufKeyFulcio, SecretRef: convertSecretKeySelectorFrom(in.Fulcio[i].SecretRef)})
	}

	if i := alphaBindingIndex(in.Tsa, rhtasv1.TufKeyTSA); i >= 0 {
		if err := serviceReferenceToAddressPort(&in.Tsa[i].ServiceReference, &out.Tsa.Address, &out.Tsa.Port); err != nil {
			return err
		}
		keys = append(keys, TufKey{Name: rhtasv1.TufKeyTSA, SecretRef: convertSecretKeySelectorFrom(in.Tsa[i].SecretRef)})
	}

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
