package v1alpha1

import (
	"reflect"
	"slices"

	rhtasv1 "github.com/securesign/operator/api/v1"
	utilconversion "github.com/securesign/operator/internal/conversion"
	"github.com/securesign/operator/internal/migration"
	apiconversion "k8s.io/apimachinery/pkg/conversion"
	"sigs.k8s.io/controller-runtime/pkg/conversion"
)

func Convert_v1alpha1_SecuresignTSAStatus_To_v1_SecuresignTSAStatus(in *SecuresignTSAStatus, out *rhtasv1.SecuresignTSAStatus, s apiconversion.Scope) error {
	if err := autoConvert_v1alpha1_SecuresignTSAStatus_To_v1_SecuresignTSAStatus(in, out, s); err != nil {
		return err
	}
	out.URL = in.Url
	if out.URL != "" {
		var err error
		if out.URL, err = buildURL(out.URL, nil, rhtasv1.TimestampPath); err != nil {
			return err
		}
	}
	return nil
}

func Convert_v1_SecuresignTSAStatus_To_v1alpha1_SecuresignTSAStatus(in *rhtasv1.SecuresignTSAStatus, out *SecuresignTSAStatus, s apiconversion.Scope) error {
	if err := autoConvert_v1_SecuresignTSAStatus_To_v1alpha1_SecuresignTSAStatus(in, out, s); err != nil {
		return err
	}
	out.Url = in.URL
	if out.Url != "" {
		var err error
		if out.Url, _, err = splitURLPath(out.Url); err != nil {
			return err
		}
	}
	return nil
}

func Convert_v1alpha1_SecuresignRekorStatus_To_v1_SecuresignRekorStatus(in *SecuresignRekorStatus, out *rhtasv1.SecuresignRekorStatus, s apiconversion.Scope) error {
	if err := autoConvert_v1alpha1_SecuresignRekorStatus_To_v1_SecuresignRekorStatus(in, out, s); err != nil {
		return err
	}
	out.URL = in.Url
	return nil
}

func Convert_v1_SecuresignRekorStatus_To_v1alpha1_SecuresignRekorStatus(in *rhtasv1.SecuresignRekorStatus, out *SecuresignRekorStatus, s apiconversion.Scope) error {
	if err := autoConvert_v1_SecuresignRekorStatus_To_v1alpha1_SecuresignRekorStatus(in, out, s); err != nil {
		return err
	}
	out.Url = in.URL
	return nil
}

func Convert_v1alpha1_SecuresignFulcioStatus_To_v1_SecuresignFulcioStatus(in *SecuresignFulcioStatus, out *rhtasv1.SecuresignFulcioStatus, s apiconversion.Scope) error {
	if err := autoConvert_v1alpha1_SecuresignFulcioStatus_To_v1_SecuresignFulcioStatus(in, out, s); err != nil {
		return err
	}
	out.URL = in.Url
	return nil
}

func Convert_v1_SecuresignFulcioStatus_To_v1alpha1_SecuresignFulcioStatus(in *rhtasv1.SecuresignFulcioStatus, out *SecuresignFulcioStatus, s apiconversion.Scope) error {
	if err := autoConvert_v1_SecuresignFulcioStatus_To_v1alpha1_SecuresignFulcioStatus(in, out, s); err != nil {
		return err
	}
	out.Url = in.URL
	return nil
}

func Convert_v1alpha1_SecuresignTufStatus_To_v1_SecuresignTufStatus(in *SecuresignTufStatus, out *rhtasv1.SecuresignTufStatus, s apiconversion.Scope) error {
	if err := autoConvert_v1alpha1_SecuresignTufStatus_To_v1_SecuresignTufStatus(in, out, s); err != nil {
		return err
	}
	out.URL = in.Url
	return nil
}

func Convert_v1_SecuresignTufStatus_To_v1alpha1_SecuresignTufStatus(in *rhtasv1.SecuresignTufStatus, out *SecuresignTufStatus, s apiconversion.Scope) error {
	if err := autoConvert_v1_SecuresignTufStatus_To_v1alpha1_SecuresignTufStatus(in, out, s); err != nil {
		return err
	}
	out.Url = in.URL
	return nil
}

func (src *Securesign) ConvertTo(dstRaw conversion.Hub) error { //nolint:gocyclo
	dst := dstRaw.(*rhtasv1.Securesign)
	if err := Convert_v1alpha1_Securesign_To_v1_Securesign(src, dst, nil); err != nil {
		return err
	}

	if err := migration.Set(dst, MigrationSearchUIData, src.Spec.Rekor.RekorSearchUI); err != nil {
		return err
	}

	restored := &rhtasv1.Securesign{}
	if ok, err := utilconversion.UnmarshalData(src, restored); err != nil {
		return err
	} else if !ok {
		// set explicit bindings and bypass the autoloading
		siblingRef := rhtasv1.ServiceReference{Ref: &rhtasv1.ServiceReferenceRef{Name: dst.Name, Namespace: dst.Namespace}, URL: ""}
		if len(dst.Spec.Tuf.Rekor) > 0 && dst.Spec.Tuf.Rekor[0].SecretRef == nil {
			dst.Spec.Tuf.Rekor[0].ServiceReference = *siblingRef.DeepCopy()
		}
		if len(dst.Spec.Tuf.Ctlog) > 0 && dst.Spec.Tuf.Ctlog[0].SecretRef == nil {
			dst.Spec.Tuf.Ctlog[0].ServiceReference = *siblingRef.DeepCopy()
		}
		if len(dst.Spec.Tuf.Fulcio) > 0 && dst.Spec.Tuf.Fulcio[0].SecretRef == nil {
			dst.Spec.Tuf.Fulcio[0].ServiceReference = *siblingRef.DeepCopy()
		}
		if dst.Spec.Tuf.Tsa != nil && len(*dst.Spec.Tuf.Tsa) > 0 && (*dst.Spec.Tuf.Tsa)[0].SecretRef == nil {
			(*dst.Spec.Tuf.Tsa)[0].ServiceReference = *siblingRef.DeepCopy()
		}
		return nil
	}
	dst.Spec.Fulcio.ImagePullSecrets = restored.Spec.Fulcio.ImagePullSecrets
	dst.Spec.Fulcio.Ingress.Annotations = restored.Spec.Fulcio.Ingress.Annotations
	dst.Spec.Fulcio.Monitoring.ServiceMonitor = restored.Spec.Fulcio.Monitoring.ServiceMonitor
	dst.Spec.Fulcio.Signer.Type = restored.Spec.Fulcio.Signer.Type
	// If original v1 had File=&{} (empty struct), preserve it
	if dst.Spec.Fulcio.Signer.File == nil && restored.Spec.Fulcio.Signer.File != nil {
		emptyFile := &rhtasv1.FulcioFile{}
		if reflect.DeepEqual(restored.Spec.Fulcio.Signer.File, emptyFile) {
			dst.Spec.Fulcio.Signer.File = &rhtasv1.FulcioFile{}
		}
	}
	// v1alpha1 inject prefix into URL - we need to restore empty URL to allow ref resolution
	if restored.Spec.Fulcio.Ctlog.URL == "" && dst.Spec.Fulcio.Ctlog.URL == "///trusted-artifact-signer" { //nolint:goconst
		dst.Spec.Fulcio.Ctlog.URL = ""
	}
	if dst.Spec.Fulcio.Ctlog.URL == "" {
		dst.Spec.Fulcio.Ctlog.Ref = restored.Spec.Fulcio.Ctlog.Ref
	}
	dst.Spec.Fulcio.PodExtensions = restored.Spec.Fulcio.PodExtensions
	dst.Spec.Fulcio.Auth = restored.Spec.Fulcio.Auth
	dst.Spec.Fulcio.Signer.PKCS11 = restored.Spec.Fulcio.Signer.PKCS11
	if dst.Spec.Fulcio.Signer.Kms == nil {
		dst.Spec.Fulcio.Signer.Kms = restored.Spec.Fulcio.Signer.Kms
	}

	if err := restore_v1_CTlog_spec(&dst.Spec.Ctlog, &restored.Spec.Ctlog); err != nil {
		return err
	}
	dst.Spec.Rekor.ImagePullSecrets = restored.Spec.Rekor.ImagePullSecrets
	dst.Spec.Rekor.Ingress.Annotations = restored.Spec.Rekor.Ingress.Annotations
	dst.Spec.Rekor.Monitoring.ServiceMonitor = restored.Spec.Rekor.Monitoring.ServiceMonitor
	dst.Spec.Rekor.PodExtensions = restored.Spec.Rekor.PodExtensions
	if dst.Spec.Rekor.Trillian.URL == "" {
		dst.Spec.Rekor.Trillian.Ref = restored.Spec.Rekor.Trillian.Ref
	}
	if dst.Spec.Rekor.Monitoring.Tuf.URL == "" {
		dst.Spec.Rekor.Monitoring.Tuf.Ref = restored.Spec.Rekor.Monitoring.Tuf.Ref
	}
	dst.Spec.Trillian.ImagePullSecrets = restored.Spec.Trillian.ImagePullSecrets
	dst.Spec.Trillian.Monitoring.ServiceMonitor = restored.Spec.Trillian.Monitoring.ServiceMonitor
	dst.Spec.Trillian.PodExtensions = restored.Spec.Trillian.PodExtensions
	if src.Spec.Trillian.Db.DatabaseSecretRef != nil {
		v1Ref := &rhtasv1.LocalObjectReference{Name: src.Spec.Trillian.Db.DatabaseSecretRef.Name}
		auth := DbSecretToAuth(v1Ref)
		if dst.Spec.Trillian.Auth == nil {
			dst.Spec.Trillian.Auth = auth
		} else {
			dst.Spec.Trillian.Auth = mergeAuths(dst.Spec.Trillian.Auth, auth)
		}
	}

	dst.Spec.Tuf.ImagePullSecrets = restored.Spec.Tuf.ImagePullSecrets
	dst.Spec.Tuf.Ingress.Annotations = restored.Spec.Tuf.Ingress.Annotations
	dst.Spec.Tuf.TrustedCA = restored.Spec.Tuf.TrustedCA
	dst.Spec.Tuf.PodExtensions = restored.Spec.Tuf.PodExtensions
	dst.Spec.Tuf.Rekor = restoreBindings(dst.Spec.Tuf.Rekor, restored.Spec.Tuf.Rekor)
	dst.Spec.Tuf.Fulcio = restoreBindingsWithOIDC(dst.Spec.Tuf.Fulcio, restored.Spec.Tuf.Fulcio)
	// v1alpha1 inject prefix into URL - we need to restore empty URL to allow ref resolution
	if i := slices.IndexFunc(dst.Spec.Tuf.Ctlog, func(b rhtasv1.TrustRootBinding) bool { return b.TargetName == rhtasv1.TufKeyCTFE }); i >= 0 {
		if j := slices.IndexFunc(restored.Spec.Tuf.Ctlog, func(b rhtasv1.TrustRootBinding) bool { return b.TargetName == rhtasv1.TufKeyCTFE }); j >= 0 &&
			restored.Spec.Tuf.Ctlog[j].URL == "" && dst.Spec.Tuf.Ctlog[i].URL == "///trusted-artifact-signer" { //nolint:goconst
			dst.Spec.Tuf.Ctlog[i].URL = ""
		}
	}
	dst.Spec.Tuf.Ctlog = restoreBindings(dst.Spec.Tuf.Ctlog, restored.Spec.Tuf.Ctlog)
	if dst.Spec.Tuf.Tsa != nil && restored.Spec.Tuf.Tsa != nil {
		restoredTsa := restoreBindings(*dst.Spec.Tuf.Tsa, *restored.Spec.Tuf.Tsa)
		dst.Spec.Tuf.Tsa = &restoredTsa
	}
	if dst.Spec.TimestampAuthority != nil && restored.Spec.TimestampAuthority != nil {
		dst.Spec.TimestampAuthority.ImagePullSecrets = restored.Spec.TimestampAuthority.ImagePullSecrets
		dst.Spec.TimestampAuthority.Ingress.Annotations = restored.Spec.TimestampAuthority.Ingress.Annotations
		dst.Spec.TimestampAuthority.Monitoring.ServiceMonitor = restored.Spec.TimestampAuthority.Monitoring.ServiceMonitor
		dst.Spec.TimestampAuthority.PodExtensions = restored.Spec.TimestampAuthority.PodExtensions
		// restore also the auth from annotation for case where no KMS or Tink is set
		dst.Spec.TimestampAuthority.Auth = mergeAuths(dst.Spec.TimestampAuthority.Auth, restored.Spec.TimestampAuthority.Auth)
	}
	return nil
}

func (dst *Securesign) ConvertFrom(srcRaw conversion.Hub) error {
	src := srcRaw.(*rhtasv1.Securesign)
	if err := Convert_v1_Securesign_To_v1alpha1_Securesign(src, dst, nil); err != nil {
		return err
	}

	var searchUI RekorSearchUI
	if ok, err := migration.Pop(src, MigrationSearchUIData, &searchUI); err != nil {
		return err
	} else if ok {
		dst.Spec.Rekor.RekorSearchUI = searchUI
	}

	return utilconversion.MarshalData(src, dst)
}
