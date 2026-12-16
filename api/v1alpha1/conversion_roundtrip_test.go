//go:build !race

/*
Copyright 2023.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1alpha1

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	rhtasv1 "github.com/securesign/operator/api/v1"
	utilconversion "github.com/securesign/operator/internal/conversion"
	"github.com/securesign/operator/internal/migration"
	tfuzzer "github.com/securesign/operator/internal/testing/fuzzer"
	core "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/apitesting/fuzzer"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	runtimeserializer "k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/conversion"
	"sigs.k8s.io/randfill"
)

func rhtasScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = rhtasv1.AddToScheme(s)
	_ = AddToScheme(s)
	return s
}

// enabledFieldsFuzzerFuncs ensures *bool Enabled fields are never nil, matching the
// CRD defaulter's guarantee (the fuzzer bypasses the API server, so we replicate it).
func enabledFieldsFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(s *rhtasv1.Ingress, c randfill.Continue) {
			c.FillNoCustom(s)
			if s.Enabled == nil {
				s.Enabled = ptr.To(c.Bool())
			}
		},
		func(s *rhtasv1.MonitoringConfig, c randfill.Continue) {
			c.FillNoCustom(s)
			if s.Metrics.Enabled == nil {
				s.Metrics.Enabled = ptr.To(c.Bool())
			}
			if s.ServiceMonitor.Enabled == nil {
				s.ServiceMonitor.Enabled = ptr.To(c.Bool())
			}
		},
		func(s *rhtasv1.TlogMonitoring, c randfill.Continue) {
			c.FillNoCustom(s)
			if s.Enabled == nil {
				s.Enabled = ptr.To(c.Bool())
			}
		},
		func(s *rhtasv1.NTPMonitoring, c randfill.Continue) {
			c.FillNoCustom(s)
			if s.Enabled == nil {
				s.Enabled = ptr.To(c.Bool())
			}
		},
	}
}

// httpURLWithPath adapts urlfuzz.HTTPURL to randServiceReference's two-arg shape.
func httpURLWithPath(c randfill.Continue, withPort bool) string {
	return tfuzzer.HTTPURL(c, withPort, c.Bool())
}

// randServiceReference generates a v1 ServiceReference with mutually exclusive URL/Ref fields.
// URL and Ref cannot both be set; conversion picks URL when present and falls back to restoring Ref from annotation.
func randServiceReference(c randfill.Continue, urlFunc func(c randfill.Continue, withPort bool) string) rhtasv1.ServiceReference {
	switch c.Intn(3) {
	case 0:
		return rhtasv1.ServiceReference{
			URL: urlFunc(c, c.Bool()),
		}
	case 1:
		ref := &rhtasv1.ServiceReferenceRef{}
		c.FillNoCustom(ref)
		return rhtasv1.ServiceReference{Ref: ref}
	default:
		return rhtasv1.ServiceReference{}
	}
}

// randTrustRootBinding wraps randServiceReference with optional SecretRef/ValidFor.
// SecretRef is mutually exclusive with Ref (TrustRootBinding XValidation).
func randTrustRootBinding(c randfill.Continue, urlFunc func(c randfill.Continue, withPort bool) string, targetName string) rhtasv1.TrustRootBinding {
	b := rhtasv1.TrustRootBinding{
		ServiceReference: randServiceReference(c, urlFunc),
		TargetName:       targetName,
	}
	if b.Ref == nil {
		b.SecretRef = &rhtasv1.SecretKeySelector{}
		c.FillNoCustom(b.SecretRef)
	}
	if c.Bool() {
		start := metav1.NewTime(time.Date(2025, time.January, 1+c.Intn(28), 0, 0, 0, 0, time.UTC))
		b.ValidFor = &rhtasv1.ValidFor{Start: &start}
		if c.Bool() {
			end := metav1.NewTime(start.Add(24 * time.Hour))
			b.ValidFor.End = &end
		}
	}
	return b
}

// randTrustRootBindings returns a legacy-named binding plus, optionally, a second
// custom-named binding. Convert serializes only [0] into v1alpha1; extras round-trip
// via annotation and are restored by TargetName match / append.
func randTrustRootBindings(c randfill.Continue, urlFunc func(c randfill.Continue, withPort bool) string, defaultTarget string) []rhtasv1.TrustRootBinding {
	bindings := []rhtasv1.TrustRootBinding{randTrustRootBinding(c, urlFunc, defaultTarget)}
	if c.Bool() {
		bindings = append(bindings, randTrustRootBinding(c, urlFunc, "custom-"+defaultTarget))
	}
	return bindings
}

func trillianServiceFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(s *TrillianSpec, c randfill.Continue) {
			c.FillNoCustom(s)
			// spec DatabaseSecretRef no field in v1
			s.Db.DatabaseSecretRef = nil
		},
		func(s *TrillianService, c randfill.Continue) {
			c.FillNoCustom(s)
			s.Address = tfuzzer.GRPCURL(c, false)
			s.Port = tfuzzer.Port(c)
		},
	}
}

func ctlogServiceFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(s *CtlogService, c randfill.Continue) {
			c.FillNoCustom(s)
			// Prefix already carries the path; a path in Address too doesn't
			// round-trip (the split point isn't recoverable), so keep Address bare.
			s.Address = tfuzzer.HTTPURL(c, false, false)
			s.Port = tfuzzer.Port(c)
			s.Prefix = tfuzzer.URLPath(c)
		},
	}
}

func rekorServiceFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(s *RekorService, c randfill.Continue) {
			c.FillNoCustom(s)
			s.Address = tfuzzer.HTTPURL(c, false, c.Bool())
			s.Port = tfuzzer.Port(c)
		},
	}
}

func tsaServiceFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(s *TsaService, c randfill.Continue) {
			c.FillNoCustom(s)
			s.Address = tfuzzer.HTTPURL(c, false, c.Bool())
			s.Port = tfuzzer.Port(c)
		},
	}
}

func tufServiceFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(s *TufService, c randfill.Continue) {
			c.FillNoCustom(s)
			s.Address = tfuzzer.HTTPURL(c, false, c.Bool())
			s.Port = tfuzzer.Port(c)
		},
		func(s *rhtasv1.MonitoringWithTLogConfig, c randfill.Continue) {
			c.FillNoCustom(s)
			s.Tuf = randServiceReference(c, httpURLWithPath)
		},
	}
}

func fulcioServiceFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(s *FulcioService, c randfill.Continue) {
			c.FillNoCustom(s)
			s.Address = tfuzzer.HTTPURL(c, false, c.Bool())
			s.Port = tfuzzer.Port(c)
		},
	}
}

// tsaSignerFuzzerFuncs constrains to one signer at a time: with multiple signers
// (Kms/Tink) their per-signer Auth merges into one v1 Auth field and can't split back.
func tsaSignerFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(s *TimestampAuthoritySigner, c randfill.Continue) {
			c.FillNoCustom(&s.CertificateChain)
			switch c.Intn(3) {
			case 0:
				s.File = &File{}
				c.FillNoCustom(s.File)
				s.File.PasswordRef = nil
				if s.File.PrivateKeyRef == nil {
					s.File.PrivateKeyRef = &SecretKeySelector{}
					c.FillNoCustom(s.File.PrivateKeyRef)
				}
			case 1:
				s.Kms = &KMS{}
				c.FillNoCustom(s.Kms)
			case 2:
				s.Tink = &Tink{}
				c.FillNoCustom(s.Tink)
				if s.Tink.KeysetRef == nil {
					s.Tink.KeysetRef = &SecretKeySelector{}
					c.FillNoCustom(s.Tink.KeysetRef)
				}
			}
		},
		func(s *rhtasv1.TimestampAuthoritySigner, c randfill.Continue) {
			c.FillNoCustom(&s.CertificateChain)
			switch c.Intn(3) {
			case 0:
				s.Type = rhtasv1.SignerTypeFile
				s.File = &rhtasv1.File{}
				c.FillNoCustom(s.File)
			case 1:
				s.Type = rhtasv1.SignerTypeKMS
				s.Kms = &rhtasv1.KMS{}
				c.FillNoCustom(s.Kms)
			case 2:
				s.Type = rhtasv1.SignerTypeTink
				s.Tink = &rhtasv1.Tink{}
				c.FillNoCustom(s.Tink)
			}
		},
	}
}

// tsaCertAuthorityFuzzerFuncs clears v1alpha1 TsaCertificateAuthority.PasswordRef and PrivateKeyRef
// which have no v1 equivalent — v1 TsaCertificateAuthority only carries the three string fields.
func tsaCertAuthorityFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(ca *TsaCertificateAuthority, c randfill.Continue) {
			c.FillNoCustom(ca)
			// no v1 equivalent in TsaCertificateAuthority
			ca.PasswordRef = nil
			ca.PrivateKeyRef = nil
		},
	}
}

func securesignFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		// v1 ServiceReference fields need per-field URL schemes (gRPC for Trillian, HTTP
		// for the rest); no single type-keyed fuzzer func can tell them apart, so set them explicitly.
		func(s *rhtasv1.Securesign, c randfill.Continue) {
			c.FillNoCustom(s)
			s.Spec.Ctlog.Trillian = randServiceReference(c, tfuzzer.GRPCURL)
			s.Spec.Rekor.Trillian = randServiceReference(c, tfuzzer.GRPCURL)
			s.Spec.Fulcio.Ctlog = randServiceReference(c, httpURLWithPath)

			s.Spec.Tuf.Ctlog = randTrustRootBindings(c, httpURLWithPath, rhtasv1.TufKeyCTFE)
			s.Spec.Tuf.Rekor = randTrustRootBindings(c, httpURLWithPath, rhtasv1.TufKeyRekor)
			fulcioBindings := randTrustRootBindings(c, httpURLWithPath, rhtasv1.TufKeyFulcio)
			s.Spec.Tuf.Fulcio = make([]rhtasv1.TrustRootBindingWithOIDC, len(fulcioBindings))
			for i, b := range fulcioBindings {
				s.Spec.Tuf.Fulcio[i] = rhtasv1.TrustRootBindingWithOIDC{
					TrustRootBinding: b,
					OIDCIssuers:      []string{tfuzzer.HTTPURL(c, c.Bool(), c.Bool())},
				}
			}
			if c.Bool() {
				s.Spec.Tuf.Tsa = randTrustRootBindings(c, httpURLWithPath, rhtasv1.TufKeyTSA)
			} else {
				s.Spec.Tuf.Tsa = nil
			}
		},
		func(s *Securesign, c randfill.Continue) {
			c.FillNoCustom(s)
			// PrivateKeyPasswordRef was removed from v1 spec; it has no roundtrip path.
			s.Spec.Ctlog.PrivateKeyPasswordRef = nil
			// ServerConfigRef is deprecated in favor of spec.sharding; it has no roundtrip path.
			s.Spec.Ctlog.ServerConfigRef = nil
		},
	}
}

// ctlogFuzzerFuncs constrains CTlog spec/status so Status.Url stays consistent with
// the Prefix suffix it's built from and Trillian ServiceReference uses gRPC URLs.
func ctlogFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(s *rhtasv1.CTlog, c randfill.Continue) {
			c.FillNoCustom(s)
			s.Spec.Trillian = randServiceReference(c, tfuzzer.GRPCURL)
			// Set Prefix on first log if it exists
			if len(s.Spec.Logs) > 0 {
				s.Spec.Logs[0].Prefix = tfuzzer.URLPath(c)
			}
			s.Status.URL = tfuzzer.HTTPURL(c, c.Bool(), false)
			if s.Status.URL != "" && len(s.Spec.Logs) > 0 {
				s.Status.URL += "/" + s.Spec.Logs[0].Prefix
			}
		},
		func(s *CTlog, c randfill.Continue) {
			c.FillNoCustom(s)
			s.Status.Url = tfuzzer.HTTPURL(c, c.Bool(), false)
			// PrivateKeyPasswordRef was removed from v1 spec; it has no roundtrip path.
			s.Spec.PrivateKeyPasswordRef = nil
			s.Status.PrivateKeyPasswordRef = nil
			// ServerConfigRef is deprecated in favor of spec.logs; it has no roundtrip path.
			s.Spec.ServerConfigRef = nil
		},
	}
}

// rekorFuzzerFuncs constrains Rekor spec so Trillian ServiceReference uses gRPC URLs.
func rekorFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(s *rhtasv1.Rekor, c randfill.Continue) {
			c.FillNoCustom(s)
			s.Spec.Trillian = randServiceReference(c, tfuzzer.GRPCURL)
		},
	}
}

// fulcioCertFuzzerFuncs clears FulcioCert.PrivateKeyPasswordRef which was removed
// from the v1 spec (FulcioFile) and has no roundtrip path through FulcioSigner.
func fulcioCertFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(f *FulcioCert, c randfill.Continue) {
			c.FillNoCustom(f)
			f.PrivateKeyPasswordRef = nil
		},
	}
}

// fulcioFuzzerFuncs constrains Fulcio spec so Ctlog ServiceReference uses HTTP URLs.
func fulcioFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(s *rhtasv1.Fulcio, c randfill.Continue) {
			c.FillNoCustom(s)
			s.Spec.Ctlog = randServiceReference(c, httpURLWithPath)
		},
	}
}

// tufFuzzerFuncs constrains Tuf spec so all ServiceReference fields use HTTP URLs.
func tufFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(s *TufSpec, c randfill.Continue) {
			c.FillNoCustom(s)
			// SigningConfigURLMode has no v1 counterpart and cannot round-trip through the hub.
			s.SigningConfigURLMode = ""
			keys := []TufKey{
				{Name: rhtasv1.TufKeyRekor},
				{Name: rhtasv1.TufKeyCTFE},
				{Name: rhtasv1.TufKeyFulcio},
			}
			if c.Bool() {
				keys = append(keys, TufKey{Name: rhtasv1.TufKeyTSA})
			} else {
				// tsa.certchain.pem absent from Keys means TSA is excluded.
				s.Tsa = TsaService{}
			}
			for i := range keys {
				if c.Bool() {
					keys[i].SecretRef = &SecretKeySelector{}
					c.FillNoCustom(keys[i].SecretRef)
				}
			}
			s.Keys = keys
		},
		func(s *rhtasv1.Tuf, c randfill.Continue) {
			c.FillNoCustom(s)
			s.Spec.Ctlog = randTrustRootBindings(c, httpURLWithPath, rhtasv1.TufKeyCTFE)
			s.Spec.Rekor = randTrustRootBindings(c, httpURLWithPath, rhtasv1.TufKeyRekor)
			fulcioBindings := randTrustRootBindings(c, httpURLWithPath, rhtasv1.TufKeyFulcio)
			s.Spec.Fulcio = make([]rhtasv1.TrustRootBindingWithOIDC, len(fulcioBindings))
			for i, b := range fulcioBindings {
				s.Spec.Fulcio[i] = rhtasv1.TrustRootBindingWithOIDC{
					TrustRootBinding: b,
					OIDCIssuers:      []string{tfuzzer.HTTPURL(c, c.Bool(), c.Bool())},
				}
			}
			if c.Bool() {
				s.Spec.Tsa = randTrustRootBindings(c, httpURLWithPath, rhtasv1.TufKeyTSA)
			} else {
				s.Spec.Tsa = nil
			}
		},
	}
}

// tsaStatusFuzzerFuncs constrains the TSA status fields for proper roundtrip.
func tsaStatusFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(s *rhtasv1.TimestampAuthorityStatus, c randfill.Continue) {
			c.FillNoCustom(s)
			s.URL = tfuzzer.HTTPURL(c, c.Bool(), false)
			if s.URL != "" {
				s.URL += rhtasv1.TimestampPath
			}
		},
		func(s *TimestampAuthorityStatus, c randfill.Continue) {
			c.FillNoCustom(s)
			s.Url = tfuzzer.HTTPURL(c, c.Bool(), false)
			// NTPMonitoring: only Config.NtpConfigRef survives roundtrip via v1 NtpConfigRef
			if s.NTPMonitoring != nil {
				var ref *LocalObjectReference
				if s.NTPMonitoring.Config != nil {
					ref = s.NTPMonitoring.Config.NtpConfigRef
				}
				if ref != nil {
					s.NTPMonitoring = &NTPMonitoring{Config: &NtpMonitoringConfig{NtpConfigRef: ref}}
				} else {
					s.NTPMonitoring = nil
				}
			}
			// Signer: only CertificateChain.CertificateChainRef and File survive v1 status roundtrip
			if s.Signer != nil {
				s.Signer.CertificateChain.RootCA = nil
				s.Signer.CertificateChain.IntermediateCA = nil
				s.Signer.CertificateChain.LeafCA = nil
				s.Signer.Kms = nil
				s.Signer.Tink = nil
			}
		},
	}
}

// rekorSignerFuzzerFuncs constrains v1 RekorSigner.Type to valid enum values and
// ensures Kms is set only when Type is "kms", so the v1↔v1alpha1 flat-string
// conversion roundtrips cleanly. It also clears v1alpha1 RekorSigner.PasswordRef,
// which has no v1 equivalent — the field was removed from the v1 API.
func rekorSignerFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(s *rhtasv1.RekorSigner, c randfill.Continue) {
			types := []string{rhtasv1.SignerTypeSecret, rhtasv1.SignerTypeMemory, rhtasv1.SignerTypeKMS}
			s.Type = types[c.Intn(len(types))]
			if s.Type == rhtasv1.SignerTypeKMS {
				var key string
				c.FillNoCustom(&key)
				s.Kms = &rhtasv1.KMS{KeyResource: "awskms://" + key}
			} else {
				s.Kms = nil
			}
			if c.Bool() {
				s.KeyRef = &rhtasv1.SecretKeySelector{}
				c.FillNoCustom(s.KeyRef)
			}
		},
		func(s *RekorSigner, c randfill.Continue) {
			c.FillNoCustom(s)
			// no v1 equivalent — removed from v1 API
			s.PasswordRef = nil
		},
	}
}

// rekorStatusFuzzerFuncs clears the signer status fields that exist on only one
// side of the conversion: v1alpha1 RekorSigner.KMS holds a URI that the slim v1
// RekorSignerStatus has no room for, and v1 RekorSignerStatus.Type was added
// after v1alpha1 was frozen. v1 is the storage version, so the operator never
// loses Type; only a read through the deprecated v1alpha1 API drops it.
func rekorStatusFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(s *RekorStatus, c randfill.Continue) {
			c.FillNoCustom(s)
			// no v1 equivalent in RekorSignerStatus
			s.Signer.KMS = ""
			// no v1 equivalent — removed from v1 API
			s.RekorSearchUIUrl = ""
		},
		func(s *rhtasv1.RekorSignerStatus, c randfill.Continue) {
			c.FillNoCustom(s)
			// no v1alpha1 equivalent — added to the v1 status after the freeze
			s.Type = ""
		},
	}
}

// fulcioStatusFuzzerFuncs clears FulcioStatus.Certificate string fields (CommonName,
// OrganizationName, OrganizationEmail) which have no v1 equivalent in FulcioCertStatus.
func fulcioStatusFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(s *FulcioStatus, c randfill.Continue) {
			c.FillNoCustom(s)
			if s.Certificate != nil {
				s.Certificate.CommonName = ""
				s.Certificate.OrganizationName = ""
				s.Certificate.OrganizationEmail = ""
			}
		},
	}
}

// trillianStatusFuzzerFuncs clears v1alpha1 TrillianStatus fields that only exist in the
// full spec types but not in the slim v1 status types (TrillianDBStatus, TrillianServiceStatus).
func trillianStatusFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(s *TrillianSpec, c randfill.Continue) {
			c.FillNoCustom(s)
			// spec DatabaseSecretRef converts to v1 Auth and is not restored on ConvertFrom
			s.Db.DatabaseSecretRef = nil
		},
		func(s *TrillianStatus, c randfill.Continue) {
			c.FillNoCustom(s)
			// no v1 equivalent in TrillianDBStatus
			s.Db.Create = nil
			s.Db.Pvc = Pvc{Name: s.Db.Pvc.Name}
			s.Db.Provider = ""
			s.Db.Uri = ""
			s.LogServer.Replicas = nil
			s.LogServer.Affinity = nil
			s.LogServer.Resources = nil
			s.LogServer.Tolerations = nil
			s.LogSigner.Replicas = nil
			s.LogSigner.Affinity = nil
			s.LogSigner.Resources = nil
			s.LogSigner.Tolerations = nil
		},
	}
}

// securesignStatusFuzzerFuncs constrains SecuresignStatus URL fields to valid HTTP
// URLs; v1 TSAStatus.URL also carries the TimestampPath suffix conversion adds/removes.
func securesignStatusFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(s *rhtasv1.SecuresignStatus, c randfill.Continue) {
			c.FillNoCustom(s)
			s.TSAStatus.URL = tfuzzer.HTTPURL(c, c.Bool(), false)
			if s.TSAStatus.URL != "" {
				s.TSAStatus.URL += rhtasv1.TimestampPath
			}
			s.RekorStatus.URL = tfuzzer.HTTPURL(c, c.Bool(), c.Bool())
			s.FulcioStatus.URL = tfuzzer.HTTPURL(c, c.Bool(), c.Bool())
			s.TufStatus.URL = tfuzzer.HTTPURL(c, c.Bool(), c.Bool())
		},
		func(s *SecuresignStatus, c randfill.Continue) {
			c.FillNoCustom(s)
			s.TSAStatus.Url = tfuzzer.HTTPURL(c, c.Bool(), false)
			s.RekorStatus.Url = tfuzzer.HTTPURL(c, c.Bool(), c.Bool())
			s.FulcioStatus.Url = tfuzzer.HTTPURL(c, c.Bool(), c.Bool())
			s.TufStatus.Url = tfuzzer.HTTPURL(c, c.Bool(), c.Bool())
		},
	}
}

// podExtensionsFuzzerFuncs registers a fuzzer for PodExtensions.
// Only AdditionalVolume is hardcoded (MaxProperties=2 schema constraint requires
// exactly one source type). All other fields use the automatic fuzzer.
func podExtensionsFuzzerFuncs(_ runtimeserializer.CodecFactory) []interface{} {
	return []interface{}{
		func(s *rhtasv1.AdditionalVolume, c randfill.Continue) {
			s.Name = "vol-" + c.String(5)
			s.AdditionalVolumeSource = rhtasv1.AdditionalVolumeSource{
				ConfigMap: &core.ConfigMapVolumeSource{
					LocalObjectReference: core.LocalObjectReference{Name: "cm-" + c.String(5)},
				},
			}
		},
	}
}

// Tests

func TestSecuresignConversion(t *testing.T) {
	t.Parallel()
	t.Run("roundtrip", utilconversion.FuzzTestFunc(utilconversion.FuzzTestFuncInput{
		Scheme: rhtasScheme(),
		Hub:    &rhtasv1.Securesign{},
		Spoke:  &Securesign{},
		HubAfterMutation: func(hub conversion.Hub) {
			migration.StripAll(hub.(*rhtasv1.Securesign))
		},
		FuzzerFuncs: []fuzzer.FuzzerFuncs{
			securesignStatusFuzzerFuncs,
			rekorSignerFuzzerFuncs,
			tsaSignerFuzzerFuncs,
			tsaStatusFuzzerFuncs,
			tsaCertAuthorityFuzzerFuncs,
			trillianServiceFuzzerFuncs,
			ctlogServiceFuzzerFuncs,
			rekorServiceFuzzerFuncs,
			fulcioServiceFuzzerFuncs,
			fulcioCertFuzzerFuncs,
			tsaServiceFuzzerFuncs,
			tufServiceFuzzerFuncs,
			tufFuzzerFuncs,
			securesignFuzzerFuncs,
			podExtensionsFuzzerFuncs,
			enabledFieldsFuzzerFuncs,
		},
	}))
}

func TestCTlogConversion(t *testing.T) {
	t.Parallel()
	t.Run("roundtrip", utilconversion.FuzzTestFunc(utilconversion.FuzzTestFuncInput{
		Scheme: rhtasScheme(),
		Hub:    &rhtasv1.CTlog{},
		Spoke:  &CTlog{},
		HubAfterMutation: func(hub conversion.Hub) {
			migration.StripAll(hub.(*rhtasv1.CTlog))
		},
		FuzzerFuncs: []fuzzer.FuzzerFuncs{
			ctlogFuzzerFuncs,
			podExtensionsFuzzerFuncs,
			trillianServiceFuzzerFuncs,
			tufServiceFuzzerFuncs,
			fulcioServiceFuzzerFuncs,
			enabledFieldsFuzzerFuncs,
		},
	}))
}

func TestRekorConversion(t *testing.T) {
	t.Parallel()
	t.Run("roundtrip", utilconversion.FuzzTestFunc(utilconversion.FuzzTestFuncInput{
		Scheme: rhtasScheme(),
		Hub:    &rhtasv1.Rekor{},
		Spoke:  &Rekor{},
		HubAfterMutation: func(hub conversion.Hub) {
			migration.StripAll(hub.(*rhtasv1.Rekor))
		},
		FuzzerFuncs: []fuzzer.FuzzerFuncs{
			rekorFuzzerFuncs,
			rekorSignerFuzzerFuncs,
			rekorStatusFuzzerFuncs,
			trillianServiceFuzzerFuncs,
			tufServiceFuzzerFuncs,
			enabledFieldsFuzzerFuncs,
		},
	}))
}

func TestFulcioConversion(t *testing.T) {
	t.Parallel()
	t.Run("roundtrip", utilconversion.FuzzTestFunc(utilconversion.FuzzTestFuncInput{
		Scheme: rhtasScheme(),
		Hub:    &rhtasv1.Fulcio{},
		Spoke:  &Fulcio{},
		FuzzerFuncs: []fuzzer.FuzzerFuncs{
			fulcioFuzzerFuncs,
			fulcioCertFuzzerFuncs,
			fulcioStatusFuzzerFuncs,
			ctlogServiceFuzzerFuncs,
			podExtensionsFuzzerFuncs,
			enabledFieldsFuzzerFuncs,
		},
	}))
}

func TestTrillianConversion(t *testing.T) {
	t.Parallel()
	t.Run("roundtrip", utilconversion.FuzzTestFunc(utilconversion.FuzzTestFuncInput{
		Scheme: rhtasScheme(),
		Hub:    &rhtasv1.Trillian{},
		Spoke:  &Trillian{},
		FuzzerFuncs: []fuzzer.FuzzerFuncs{
			trillianStatusFuzzerFuncs,
			enabledFieldsFuzzerFuncs,
		},
	}))
}

func TestTufConversion(t *testing.T) {
	t.Parallel()
	t.Run("roundtrip", utilconversion.FuzzTestFunc(utilconversion.FuzzTestFuncInput{
		Scheme: rhtasScheme(),
		Hub:    &rhtasv1.Tuf{},
		Spoke:  &Tuf{},
		FuzzerFuncs: []fuzzer.FuzzerFuncs{
			tufFuzzerFuncs,
			enabledFieldsFuzzerFuncs,
			ctlogServiceFuzzerFuncs,
			rekorServiceFuzzerFuncs,
			fulcioServiceFuzzerFuncs,
			tsaServiceFuzzerFuncs,
		},
	}))
}

func TestTufDefaultedKeysRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name  string
		rekor []rhtasv1.TrustRootBinding
	}{
		{name: "empty"},
		{name: "v1-only Rekor binding", rekor: []rhtasv1.TrustRootBinding{{
			TargetName:       "rekor-prod.pub",
			ServiceReference: rhtasv1.ServiceReference{URL: "https://rekor.example.com"},
		}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := &rhtasv1.Tuf{Spec: rhtasv1.TufSpec{Rekor: tc.rekor}}
			original.Spec.SetDefaults()
			alpha := &Tuf{}
			if err := alpha.ConvertFrom(original.DeepCopy()); err != nil {
				t.Fatal(err)
			}
			if len(alpha.Spec.Keys) != 0 {
				t.Fatalf("expected no visible alpha keys, got %v", alpha.Spec.Keys)
			}

			// An alpha update omits the empty keys list. The CRD supplies these defaults.
			alpha.Spec.Keys = []TufKey{
				{Name: rhtasv1.TufKeyRekor},
				{Name: rhtasv1.TufKeyCTFE},
				{Name: rhtasv1.TufKeyFulcio},
				{Name: rhtasv1.TufKeyTSA},
			}
			alpha.Spec.Ctlog.Prefix = v1alpha1Prefix
			restored := &rhtasv1.Tuf{}
			if err := alpha.ConvertTo(restored); err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(original.Spec, restored.Spec); diff != "" {
				t.Errorf("v1 spec after round trip (-want +got):\n%s", diff)
			}
		})
	}
}

func TestTimestampAuthorityConversion(t *testing.T) {
	t.Parallel()
	t.Run("roundtrip", utilconversion.FuzzTestFunc(utilconversion.FuzzTestFuncInput{
		Scheme: rhtasScheme(),
		Hub:    &rhtasv1.TimestampAuthority{},
		Spoke:  &TimestampAuthority{},
		FuzzerFuncs: []fuzzer.FuzzerFuncs{
			tsaStatusFuzzerFuncs,
			tsaSignerFuzzerFuncs,
			tsaCertAuthorityFuzzerFuncs,
			enabledFieldsFuzzerFuncs,
		},
	}))
}
