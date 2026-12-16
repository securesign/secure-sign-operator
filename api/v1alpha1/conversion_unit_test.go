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
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	rhtasv1 "github.com/securesign/operator/api/v1"
	utilconversion "github.com/securesign/operator/internal/conversion"
	"github.com/securesign/operator/internal/migration"
	core "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

// stripConversionData removes the conversion-data annotation that MarshalData
// adds during hub->spoke conversion, so unit tests can compare spoke objects.
func stripConversionData(obj metav1.Object) {
	a := obj.GetAnnotations()
	delete(a, utilconversion.DataAnnotation)
	if len(a) == 0 {
		a = nil
	}
	obj.SetAnnotations(a)
}

// conversionTestCase defines a single conversion test case.
type conversionTestCase struct {
	name  string
	hub   func() *rhtasv1.Securesign
	spoke func() *Securesign
}

func TestSecuresignConversionUnit(t *testing.T) {
	tests := []conversionTestCase{
		{
			name: "empty spec round-trips",
			hub: func() *rhtasv1.Securesign {
				tufService := rhtasv1.ServiceReference{Ref: &rhtasv1.ServiceReferenceRef{Name: "test", Namespace: "default"}}
				// Enabled fields must be explicitly set: v1alpha1 uses bare bool, so
				// nil *bool → false → &false after roundtrip. In production the CRD
				// defaulter guarantees these are never nil.
				return &rhtasv1.Securesign{
					ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: "default"},
					Spec: rhtasv1.SecuresignSpec{
						Rekor: rhtasv1.RekorSpec{
							Ingress: rhtasv1.Ingress{Enabled: ptr.To(false)},
							Monitoring: rhtasv1.MonitoringWithTLogConfig{
								MonitoringConfig: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
								TLog:             rhtasv1.TlogMonitoring{Enabled: ptr.To(false)},
							},
						},
						Fulcio: rhtasv1.FulcioSpec{
							Signer:     rhtasv1.FulcioSigner{Type: "file"},
							Ingress:    rhtasv1.Ingress{Enabled: ptr.To(false)},
							Monitoring: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
						},
						Trillian: rhtasv1.TrillianSpec{
							Monitoring: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
						},
						Ctlog: rhtasv1.CTlogSpec{
							Monitoring: rhtasv1.MonitoringWithTLogConfig{
								MonitoringConfig: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
								TLog:             rhtasv1.TlogMonitoring{Enabled: ptr.To(false)},
							},
						},
						Tuf: rhtasv1.TufSpec{
							Ingress: rhtasv1.Ingress{Enabled: ptr.To(false)},
							Ctlog:   []rhtasv1.TrustRootBinding{{ServiceReference: tufService, TargetName: rhtasv1.TufKeyCTFE}},
							Rekor:   []rhtasv1.TrustRootBinding{{ServiceReference: tufService, TargetName: rhtasv1.TufKeyRekor}},
							Fulcio:  []rhtasv1.TrustRootBindingWithOIDC{{TrustRootBinding: rhtasv1.TrustRootBinding{ServiceReference: tufService, TargetName: rhtasv1.TufKeyFulcio}}},
						},
					},
				}
			},
			spoke: func() *Securesign {
				return &Securesign{
					ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: "default"},
					Spec: SecuresignSpec{
						Tuf: TufSpec{
							Keys: []TufKey{
								{Name: "rekor.pub"},
								{Name: "ctfe.pub"},
								{Name: "fulcio_v1.crt.pem"},
							},
						},
					},
				}
			},
		},
		{
			name: "full spec with all components",
			hub: func() *rhtasv1.Securesign {
				tufService := rhtasv1.ServiceReference{Ref: &rhtasv1.ServiceReferenceRef{Name: "test", Namespace: "ns"}}
				return &rhtasv1.Securesign{
					ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: "ns"},
					Spec: rhtasv1.SecuresignSpec{
						Rekor: rhtasv1.RekorSpec{
							PodRequirements: rhtasv1.PodRequirements{Replicas: ptr.To[int32](2)},
							TreeID:          ptr.To[int64](12345),
							Signer:          rhtasv1.RekorSigner{Type: rhtasv1.SignerTypeSecret},
							Ingress:         rhtasv1.Ingress{Enabled: ptr.To(false)},
							Monitoring: rhtasv1.MonitoringWithTLogConfig{
								MonitoringConfig: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
								TLog:             rhtasv1.TlogMonitoring{Enabled: ptr.To(false)},
							},
						},
						Fulcio: rhtasv1.FulcioSpec{
							Config: rhtasv1.FulcioConfig{
								OIDCIssuers: []rhtasv1.OIDCIssuer{
									{Issuer: "https://accounts.google.com", ClientID: "sigstore", Type: "email"},
								},
							},
							Signer:     rhtasv1.FulcioSigner{Type: "file", CertificateChain: rhtasv1.FulcioCertificateChain{OrganizationName: "Red Hat"}},
							Ingress:    rhtasv1.Ingress{Enabled: ptr.To(false)},
							Monitoring: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
						},
						Trillian: rhtasv1.TrillianSpec{
							Db:         rhtasv1.TrillianDB{Create: ptr.To(true)},
							Monitoring: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
						},
						Ctlog: rhtasv1.CTlogSpec{
							Logs: []rhtasv1.CTLogConfig{
								{
									LogId:  ptr.To[int64](67890),
									Prefix: "trusted-artifact-signer",
									Active: ptr.To(true),
									Signer: &rhtasv1.CTlogSigner{Type: "file"},
								},
							},
							Monitoring: rhtasv1.MonitoringWithTLogConfig{
								MonitoringConfig: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
								TLog:             rhtasv1.TlogMonitoring{Enabled: ptr.To(false)},
							},
						},
						Tuf: rhtasv1.TufSpec{
							Ingress: rhtasv1.Ingress{Enabled: ptr.To(false)},
							Ctlog:   []rhtasv1.TrustRootBinding{{ServiceReference: tufService, TargetName: rhtasv1.TufKeyCTFE}},
							Rekor:   []rhtasv1.TrustRootBinding{{ServiceReference: tufService, TargetName: rhtasv1.TufKeyRekor}},
							Fulcio:  []rhtasv1.TrustRootBindingWithOIDC{{TrustRootBinding: rhtasv1.TrustRootBinding{ServiceReference: tufService, TargetName: rhtasv1.TufKeyFulcio}}},
							Tsa:     []rhtasv1.TrustRootBinding{{ServiceReference: tufService, TargetName: rhtasv1.TufKeyTSA}},
						},
						TimestampAuthority: &rhtasv1.TimestampAuthoritySpec{
							Signer: rhtasv1.TimestampAuthoritySigner{
								Type: rhtasv1.SignerTypeFile,
								CertificateChain: rhtasv1.CertificateChain{
									RootCA: &rhtasv1.TsaCertificateAuthority{
										OrganizationName: "Red Hat",
									},
								},
							},
							Ingress:       rhtasv1.Ingress{Enabled: ptr.To(false)},
							Monitoring:    rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
							NTPMonitoring: rhtasv1.NTPMonitoring{Enabled: ptr.To(false)},
						},
					},
				}
			},
			spoke: func() *Securesign {
				return &Securesign{
					ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: "ns"},
					Spec: SecuresignSpec{
						Rekor: RekorSpec{
							PodRequirements: PodRequirements{Replicas: ptr.To[int32](2)},
							TreeID:          ptr.To[int64](12345),
							Signer:          RekorSigner{KMS: "secret"},
						},
						Fulcio: FulcioSpec{
							Config: FulcioConfig{
								OIDCIssuers: []OIDCIssuer{
									{Issuer: "https://accounts.google.com", ClientID: "sigstore", Type: "email"},
								},
							},
							Certificate: FulcioCert{OrganizationName: "Red Hat"},
						},
						Trillian: TrillianSpec{
							Db: TrillianDB{Create: ptr.To(true)},
						},
						Ctlog: CTlogSpec{
							TreeID: ptr.To[int64](67890),
						},
						Tuf: TufSpec{
							Keys: []TufKey{
								{Name: "rekor.pub"},
								{Name: "ctfe.pub"},
								{Name: "fulcio_v1.crt.pem"},
								{Name: rhtasv1.TufKeyTSA},
							},
						},
						TimestampAuthority: &TimestampAuthoritySpec{
							Signer: TimestampAuthoritySigner{
								CertificateChain: CertificateChain{
									RootCA: &TsaCertificateAuthority{
										OrganizationName: "Red Hat",
									},
								},
							},
						},
					},
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name+"/v1_to_v1alpha1", func(t *testing.T) {
			hub := tt.hub()
			expectedSpoke := tt.spoke()

			gotSpoke := &Securesign{}
			if err := gotSpoke.ConvertFrom(hub); err != nil {
				t.Fatalf("ConvertFrom failed: %v", err)
			}

			stripConversionData(gotSpoke)
			if !equality.Semantic.DeepEqual(expectedSpoke, gotSpoke) {
				t.Errorf("v1 -> v1alpha1 mismatch (-want +got):\n%s", cmp.Diff(expectedSpoke, gotSpoke))
			}
		})

		t.Run(tt.name+"/v1alpha1_to_v1", func(t *testing.T) {
			spoke := tt.spoke()
			expectedHub := tt.hub()

			gotHub := &rhtasv1.Securesign{}
			if err := spoke.ConvertTo(gotHub); err != nil {
				t.Fatalf("ConvertTo failed: %v", err)
			}

			migration.StripAll(gotHub)
			if !equality.Semantic.DeepEqual(expectedHub, gotHub) {
				t.Errorf("v1alpha1 -> v1 mismatch (-want +got):\n%s", cmp.Diff(expectedHub, gotHub))
			}
		})
	}
}

func TestLegacySecuresignTufBindings(t *testing.T) {
	legacy := &Securesign{
		ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: "upgrade"},
		Spec: SecuresignSpec{
			Tuf: TufSpec{
				Ctlog: CtlogService{Prefix: "trusted-artifact-signer"},
				Keys: []TufKey{
					{Name: rhtasv1.TufKeyRekor},
					{Name: rhtasv1.TufKeyCTFE},
					{Name: rhtasv1.TufKeyFulcio},
					{Name: rhtasv1.TufKeyTSA},
				},
			},
			TimestampAuthority: &TimestampAuthoritySpec{},
		},
	}
	sibling := rhtasv1.ServiceReference{Ref: &rhtasv1.ServiceReferenceRef{Name: legacy.Name, Namespace: legacy.Namespace}}
	want := rhtasv1.TrustRootSnapshot{
		Rekor: []rhtasv1.TrustRootBinding{{ServiceReference: sibling, TargetName: rhtasv1.TufKeyRekor}},
		Ctlog: []rhtasv1.TrustRootBinding{{ServiceReference: sibling, TargetName: rhtasv1.TufKeyCTFE}},
		Fulcio: []rhtasv1.TrustRootBindingWithOIDC{{TrustRootBinding: rhtasv1.TrustRootBinding{
			ServiceReference: sibling, TargetName: rhtasv1.TufKeyFulcio,
		}}},
		Tsa: []rhtasv1.TrustRootBinding{{ServiceReference: sibling, TargetName: rhtasv1.TufKeyTSA}},
	}

	hub := &rhtasv1.Securesign{}
	if err := legacy.ConvertTo(hub); err != nil {
		t.Fatalf("ConvertTo failed: %v", err)
	}
	spec := hub.Spec.Tuf
	got := rhtasv1.TrustRootSnapshot{Rekor: spec.Rekor, Ctlog: spec.Ctlog, Fulcio: spec.Fulcio, Tsa: spec.Tsa}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("legacy TUF bindings mismatch (-want +got):\n%s", diff)
	}

	legacy.Spec.Tuf.Rekor.Address = "https://rekor.example.com"
	legacy.Spec.Tuf.Keys = []TufKey{
		{
			Name:      rhtasv1.TufKeyRekor,
			SecretRef: &SecretKeySelector{LocalObjectReference: LocalObjectReference{Name: "custom-keys"}, Key: "public"},
		},
		{Name: rhtasv1.TufKeyCTFE},
		{Name: rhtasv1.TufKeyFulcio},
	}
	legacy.Spec.Tuf.Ctlog.Prefix = "custom-entry"
	legacy.Spec.Tuf.Fulcio.Address = "https://fulcio.example.com"
	hub = &rhtasv1.Securesign{}
	if err := legacy.ConvertTo(hub); err != nil {
		t.Fatalf("ConvertTo failed: %v", err)
	}
	want.Rekor[0] = rhtasv1.TrustRootBinding{
		ServiceReference: rhtasv1.ServiceReference{URL: "https://rekor.example.com"},
		SecretRef:        &rhtasv1.SecretKeySelector{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "custom-keys"}, Key: "public"},
		TargetName:       rhtasv1.TufKeyRekor,
	}
	want.Ctlog[0].ServiceReference = rhtasv1.ServiceReference{URL: "///custom-entry"}
	want.Fulcio[0].ServiceReference = rhtasv1.ServiceReference{URL: legacy.Spec.Tuf.Fulcio.Address}
	want.Tsa = nil
	spec = hub.Spec.Tuf
	got = rhtasv1.TrustRootSnapshot{Rekor: spec.Rekor, Ctlog: spec.Ctlog, Fulcio: spec.Fulcio, Tsa: spec.Tsa}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("legacy TUF endpoint overrides mismatch (-want +got):\n%s", diff)
	}

	roundTripped := &Securesign{}
	if err := roundTripped.ConvertFrom(hub); err != nil {
		t.Fatalf("ConvertFrom failed: %v", err)
	}
	if diff := cmp.Diff(legacy.Spec.Tuf.Keys, roundTripped.Spec.Tuf.Keys); diff != "" {
		t.Errorf("legacy TUF key selection changed on round-trip (-want +got):\n%s", diff)
	}
}

func TestUnnamedV1TufBindingEditedThroughAlpha(t *testing.T) {
	// 1.5.x stored the URL and secret without a targetName.
	binding := rhtasv1.TrustRootBinding{
		ServiceReference: rhtasv1.ServiceReference{URL: "https://old.example.com"},
		SecretRef:        &rhtasv1.SecretKeySelector{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "old-key"}, Key: "public"},
	}
	hub := &rhtasv1.Tuf{Spec: rhtasv1.TufSpec{Rekor: []rhtasv1.TrustRootBinding{binding}}}
	spoke := &Tuf{}
	if err := spoke.ConvertFrom(hub); err != nil {
		t.Fatal(err)
	}
	wantKeys := []TufKey{{Name: rhtasv1.TufKeyRekor, SecretRef: &SecretKeySelector{LocalObjectReference: LocalObjectReference{Name: "old-key"}, Key: "public"}}}
	if diff := cmp.Diff(wantKeys, spoke.Spec.Keys); diff != "" {
		t.Errorf("alpha keys (-want +got):\n%s", diff)
	}
	if spoke.Spec.Rekor.Address != binding.URL {
		t.Errorf("alpha Rekor address = %q, want %q", spoke.Spec.Rekor.Address, binding.URL)
	}
	spoke.Spec.Rekor.Address = "https://new.example.com"
	spoke.Spec.Keys = []TufKey{{Name: rhtasv1.TufKeyRekor}}
	updated := &rhtasv1.Tuf{}
	if err := spoke.ConvertTo(updated); err != nil {
		t.Fatal(err)
	}
	want := []rhtasv1.TrustRootBinding{{ServiceReference: rhtasv1.ServiceReference{URL: spoke.Spec.Rekor.Address}, TargetName: rhtasv1.TufKeyRekor}}
	if diff := cmp.Diff(want, updated.Spec.Rekor); diff != "" {
		t.Errorf("v1 bindings after alpha edit (-want +got):\n%s", diff)
	}
}

func TestLegacyTufKeyRemoval(t *testing.T) {
	binding := func(target, service string) rhtasv1.TrustRootBinding {
		return rhtasv1.TrustRootBinding{
			TargetName: target,
			ServiceReference: rhtasv1.ServiceReference{
				Ref: &rhtasv1.ServiceReferenceRef{Name: service, Namespace: "default"},
			},
		}
	}
	spec := rhtasv1.TufSpec{
		Rekor: []rhtasv1.TrustRootBinding{binding(rhtasv1.TufKeyRekor, "rekor"), binding("custom-rekor.pub", "custom-rekor")},
		Ctlog: []rhtasv1.TrustRootBinding{binding(rhtasv1.TufKeyCTFE, "ctlog"), binding("custom-ctfe.pub", "custom-ctlog")},
		Fulcio: []rhtasv1.TrustRootBindingWithOIDC{
			{TrustRootBinding: binding(rhtasv1.TufKeyFulcio, "fulcio")},
			{TrustRootBinding: binding("custom-fulcio.pem", "custom-fulcio"), OIDCIssuers: []string{"https://issuer.example.com"}},
		},
		Tsa: []rhtasv1.TrustRootBinding{binding(rhtasv1.TufKeyTSA, "tsa"), binding("custom-tsa.pem", "custom-tsa")},
	}
	bindings := func(spec rhtasv1.TufSpec) rhtasv1.TrustRootSnapshot {
		return rhtasv1.TrustRootSnapshot{Rekor: spec.Rekor, Ctlog: spec.Ctlog, Fulcio: spec.Fulcio, Tsa: spec.Tsa}
	}
	tests := []struct {
		key    string
		remove func(*rhtasv1.TrustRootSnapshot)
	}{
		{key: rhtasv1.TufKeyRekor, remove: func(c *rhtasv1.TrustRootSnapshot) { c.Rekor = c.Rekor[1:] }},
		{key: rhtasv1.TufKeyCTFE, remove: func(c *rhtasv1.TrustRootSnapshot) { c.Ctlog = c.Ctlog[1:] }},
		{key: rhtasv1.TufKeyFulcio, remove: func(c *rhtasv1.TrustRootSnapshot) { c.Fulcio = c.Fulcio[1:] }},
		{key: rhtasv1.TufKeyTSA, remove: func(c *rhtasv1.TrustRootSnapshot) { c.Tsa = c.Tsa[1:] }},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			want := bindings(spec)
			tt.remove(&want)
			removeKey := func(t *testing.T, spec *TufSpec) {
				t.Helper()
				index := slices.IndexFunc(spec.Keys, func(k TufKey) bool { return k.Name == tt.key })
				if index < 0 {
					t.Fatalf("expected legacy key %q before deletion", tt.key)
				}
				spec.Keys = slices.Delete(spec.Keys, index, index+1)
			}
			checkBindings := func(t *testing.T, got rhtasv1.TufSpec) {
				t.Helper()
				if diff := cmp.Diff(want, bindings(got)); diff != "" {
					t.Errorf("TUF bindings mismatch (-want +got):\n%s", diff)
				}
			}

			t.Run("Tuf", func(t *testing.T) {
				spoke := &Tuf{}
				if err := spoke.ConvertFrom(&rhtasv1.Tuf{Spec: spec}); err != nil {
					t.Fatalf("ConvertFrom failed: %v", err)
				}
				removeKey(t, &spoke.Spec)
				got := &rhtasv1.Tuf{}
				if err := spoke.ConvertTo(got); err != nil {
					t.Fatalf("ConvertTo failed: %v", err)
				}
				checkBindings(t, got.Spec)
			})

			t.Run("Securesign", func(t *testing.T) {
				spoke := &Securesign{}
				if err := spoke.ConvertFrom(&rhtasv1.Securesign{Spec: rhtasv1.SecuresignSpec{
					Tuf:                spec,
					TimestampAuthority: &rhtasv1.TimestampAuthoritySpec{},
				}}); err != nil {
					t.Fatalf("ConvertFrom failed: %v", err)
				}
				removeKey(t, &spoke.Spec.Tuf)
				got := &rhtasv1.Securesign{}
				if err := spoke.ConvertTo(got); err != nil {
					t.Fatalf("ConvertTo failed: %v", err)
				}
				checkBindings(t, got.Spec.Tuf)
			})
		})
	}
}

func TestCTlogConversionUnit(t *testing.T) {
	tests := []struct {
		name  string
		hub   *rhtasv1.CTlog
		spoke *CTlog
	}{
		{
			name: "basic fields with status url",
			hub: &rhtasv1.CTlog{
				ObjectMeta: metav1.ObjectMeta{Name: "ctlog", Namespace: "default"},
				Spec: rhtasv1.CTlogSpec{
					Logs: []rhtasv1.CTLogConfig{
						{
							LogId:  ptr.To[int64](999),
							Prefix: "trusted-artifact-signer",
							Signer: &rhtasv1.CTlogSigner{Type: "file"},
							Active: ptr.To(true),
						},
					},
					MaxCertChainSize: ptr.To[int64](153600),
					Trillian:         rhtasv1.ServiceReference{URL: "ctlog.rhtas.example.com:8090"},
					Monitoring: rhtasv1.MonitoringWithTLogConfig{
						MonitoringConfig: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
						TLog:             rhtasv1.TlogMonitoring{Enabled: ptr.To(false)},
					},
				},
				Status: rhtasv1.CTlogStatus{
					URL: "https://ctlog.rhtas.example.com/trusted-artifact-signer",
				},
			},
			spoke: &CTlog{
				ObjectMeta: metav1.ObjectMeta{Name: "ctlog", Namespace: "default"},
				Spec: CTlogSpec{
					TreeID:           ptr.To[int64](999),
					MaxCertChainSize: ptr.To[int64](153600),
					Trillian:         TrillianService{Address: "ctlog.rhtas.example.com", Port: ptr.To[int32](8090)},
				},
				Status: CTlogStatus{
					Url: "https://ctlog.rhtas.example.com",
				},
			},
		},
		{
			name: "multiple logs preserve active selection",
			hub: &rhtasv1.CTlog{
				ObjectMeta: metav1.ObjectMeta{Name: "ctlog", Namespace: "default"},
				Spec: rhtasv1.CTlogSpec{
					Logs: []rhtasv1.CTLogConfig{
						{
							LogId:  ptr.To[int64](999),
							Prefix: v1alpha1Prefix,
							Signer: &rhtasv1.CTlogSigner{Type: rhtasv1.SignerTypeFile},
							Active: ptr.To(false),
						},
						{
							Prefix: "rotated-log",
							Active: ptr.To(true),
						},
					},
					Monitoring: rhtasv1.MonitoringWithTLogConfig{
						MonitoringConfig: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}},
						TLog:             rhtasv1.TlogMonitoring{Enabled: ptr.To(false)},
					},
				},
			},
			spoke: &CTlog{
				ObjectMeta: metav1.ObjectMeta{Name: "ctlog", Namespace: "default"},
				Spec: CTlogSpec{
					TreeID: ptr.To[int64](999),
				},
			},
		},
		{
			name: "grpc trillian with dns default authority",
			hub: &rhtasv1.CTlog{
				ObjectMeta: metav1.ObjectMeta{Name: "ctlog", Namespace: "default"},
				Spec: rhtasv1.CTlogSpec{
					Trillian: rhtasv1.ServiceReference{URL: "dns:///trillian-logserver.ns.svc:8091"},
					Monitoring: rhtasv1.MonitoringWithTLogConfig{
						MonitoringConfig: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
						TLog:             rhtasv1.TlogMonitoring{Enabled: ptr.To(false)},
					},
				},
			},
			spoke: &CTlog{
				ObjectMeta: metav1.ObjectMeta{Name: "ctlog", Namespace: "default"},
				Spec: CTlogSpec{
					Trillian: TrillianService{Address: "dns:///trillian-logserver.ns.svc", Port: ptr.To[int32](8091)},
				},
			},
		},
		{
			name: "grpc trillian with explicit authority",
			hub: &rhtasv1.CTlog{
				ObjectMeta: metav1.ObjectMeta{Name: "ctlog", Namespace: "default"},
				Spec: rhtasv1.CTlogSpec{
					Trillian: rhtasv1.ServiceReference{URL: "dns://authority:53/trillian-logserver.ns.svc:8091"},
					Monitoring: rhtasv1.MonitoringWithTLogConfig{
						MonitoringConfig: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
						TLog:             rhtasv1.TlogMonitoring{Enabled: ptr.To(false)},
					},
				},
			},
			spoke: &CTlog{
				ObjectMeta: metav1.ObjectMeta{Name: "ctlog", Namespace: "default"},
				Spec: CTlogSpec{
					Trillian: TrillianService{Address: "dns://authority:53/trillian-logserver.ns.svc", Port: ptr.To[int32](8091)},
				},
			},
		},
		{
			name: "key refs and root certificates",
			hub: &rhtasv1.CTlog{
				ObjectMeta: metav1.ObjectMeta{Name: "ctlog", Namespace: "default"},
				Spec: rhtasv1.CTlogSpec{
					Logs: []rhtasv1.CTLogConfig{
						{
							Prefix: "trusted-artifact-signer",
							Signer: &rhtasv1.CTlogSigner{
								Type: "file",
								File: &rhtasv1.CTlogFile{
									PrivateKeyRef: &rhtasv1.SecretKeySelector{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "ctlog-secret"}, Key: "private"},
									PublicKeyRef:  &rhtasv1.SecretKeySelector{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "ctlog-secret"}, Key: "public"},
								},
							},
							RootCerts: []rhtasv1.SecretKeySelector{
								{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "root-cert"}, Key: "ca.crt"},
							},
							Active: ptr.To(true),
						},
					},
					Monitoring: rhtasv1.MonitoringWithTLogConfig{
						MonitoringConfig: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
						TLog:             rhtasv1.TlogMonitoring{Enabled: ptr.To(false)},
					},
				},
				Status: rhtasv1.CTlogStatus{
					URL: "http://ctlog.default.svc/trusted-artifact-signer",
				},
			},
			spoke: &CTlog{
				ObjectMeta: metav1.ObjectMeta{Name: "ctlog", Namespace: "default"},
				Spec: CTlogSpec{
					PrivateKeyRef: &SecretKeySelector{LocalObjectReference: LocalObjectReference{Name: "ctlog-secret"}, Key: "private"},
					PublicKeyRef:  &SecretKeySelector{LocalObjectReference: LocalObjectReference{Name: "ctlog-secret"}, Key: "public"},
					RootCertificates: []SecretKeySelector{
						{LocalObjectReference: LocalObjectReference{Name: "root-cert"}, Key: "ca.crt"},
					},
				},
				Status: CTlogStatus{
					Url: "http://ctlog.default.svc",
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name+"/v1_to_v1alpha1", func(t *testing.T) {
			gotSpoke := &CTlog{}
			if err := gotSpoke.ConvertFrom(tt.hub); err != nil {
				t.Fatalf("ConvertFrom failed: %v", err)
			}
			stripConversionData(gotSpoke)
			if !equality.Semantic.DeepEqual(tt.spoke, gotSpoke) {
				t.Errorf("mismatch (-want +got):\n%s", cmp.Diff(tt.spoke, gotSpoke))
			}
		})
		t.Run(tt.name+"/v1alpha1_to_v1", func(t *testing.T) {
			spoke := tt.spoke.DeepCopy()
			if err := utilconversion.MarshalData(tt.hub, spoke); err != nil {
				t.Fatalf("MarshalData failed: %v", err)
			}
			gotHub := &rhtasv1.CTlog{}
			if err := spoke.ConvertTo(gotHub); err != nil {
				t.Fatalf("ConvertTo failed: %v", err)
			}
			if !equality.Semantic.DeepEqual(tt.hub, gotHub) {
				t.Errorf("mismatch (-want +got):\n%s", cmp.Diff(tt.hub, gotHub))
			}
		})
	}
}

// TestCTlogConversionRegressionLegacy tests conversion of legacy v1alpha1 CTlogs
// that have empty Spec but populated Status (from years of auto-generated operation).
// These objects don't have conversion-data annotations and would lose their signer
// keys if not handled specially during conversion.
func TestCTlogConversionRegressionLegacy(t *testing.T) {
	// Simulate a legacy v1alpha1 object with an auto-generated tree and signer.
	legacyV1Alpha1 := &CTlog{
		ObjectMeta: metav1.ObjectMeta{Name: "ctlog", Namespace: "default"},
		Spec:       CTlogSpec{},
		Status: CTlogStatus{
			TreeID: ptr.To(int64(123456)),
			PrivateKeyRef: &SecretKeySelector{
				LocalObjectReference: LocalObjectReference{Name: "ctlog-keys-ctlog-xyz99"},
				Key:                  "private",
			},
			PublicKeyRef: &SecretKeySelector{
				LocalObjectReference: LocalObjectReference{Name: "ctlog-keys-ctlog-xyz99"},
				Key:                  "public",
			},
		},
	}

	// Convert without MarshalData annotation (simulating real legacy object)
	v1Hub := &rhtasv1.CTlog{}
	if err := legacyV1Alpha1.ConvertTo(v1Hub); err != nil {
		t.Fatalf("ConvertTo failed: %v", err)
	}
	if len(v1Hub.Status.Logs) != 1 {
		t.Fatalf("expected one converted status log, got %d", len(v1Hub.Status.Logs))
	}
	statusLog := v1Hub.Status.Logs[0]
	if statusLog.LogId == nil || *statusLog.LogId != 123456 {
		t.Errorf("TreeID was not preserved: %v", statusLog.LogId)
	}
	if statusLog.PrivateKeyRef == nil || statusLog.PrivateKeyRef.Name != "ctlog-keys-ctlog-xyz99" || statusLog.PrivateKeyRef.Key != "private" {
		t.Errorf("private key reference was not preserved: %#v", statusLog.PrivateKeyRef)
	}
	if statusLog.PublicKeyRef == nil || statusLog.PublicKeyRef.Name != "ctlog-keys-ctlog-xyz99" || statusLog.PublicKeyRef.Key != "public" {
		t.Errorf("public key reference was not preserved: %#v", statusLog.PublicKeyRef)
	}

}

func TestRekorConversionUnit(t *testing.T) {
	tests := []struct {
		name  string
		hub   *rhtasv1.Rekor
		spoke *Rekor
	}{
		{
			name: "basic fields with PVC and attestations",
			hub: &rhtasv1.Rekor{
				ObjectMeta: metav1.ObjectMeta{Name: "rekor", Namespace: "default"},
				Spec: rhtasv1.RekorSpec{
					TreeID:   ptr.To[int64](111),
					Trillian: rhtasv1.ServiceReference{URL: "trillian:8091"},
					Attestations: rhtasv1.RekorAttestations{
						Enabled: ptr.To(true),
						URL:     "file:///var/run/attestations?no_tmp_dir=true",
						Pvc: rhtasv1.Pvc{
							Size:   ptr.To(resource.MustParse("5Gi")),
							Retain: ptr.To(true),
						},
					},
					Signer:    rhtasv1.RekorSigner{Type: rhtasv1.SignerTypeSecret},
					TrustedCA: &rhtasv1.LocalObjectReference{Name: "trusted-ca"},
					Ingress:   rhtasv1.Ingress{Enabled: ptr.To(false)},
					Monitoring: rhtasv1.MonitoringWithTLogConfig{
						MonitoringConfig: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
						TLog:             rhtasv1.TlogMonitoring{Enabled: ptr.To(false)},
					},
				},
			},
			spoke: &Rekor{
				ObjectMeta: metav1.ObjectMeta{Name: "rekor", Namespace: "default"},
				Spec: RekorSpec{
					TreeID:   ptr.To[int64](111),
					Trillian: TrillianService{Address: "trillian", Port: ptr.To[int32](8091)},
					Pvc: Pvc{
						Size:   ptr.To(resource.MustParse("5Gi")),
						Retain: ptr.To(true),
					},
					Attestations: RekorAttestations{
						Enabled: ptr.To(true),
						Url:     "file:///var/run/attestations?no_tmp_dir=true",
					},
					Signer:    RekorSigner{KMS: "secret"},
					TrustedCA: &LocalObjectReference{Name: "trusted-ca"},
				},
			},
		},
		{
			name: "status signer cross-type conversion",
			hub: &rhtasv1.Rekor{
				ObjectMeta: metav1.ObjectMeta{Name: "rekor", Namespace: "default"},
				Spec: rhtasv1.RekorSpec{
					Ingress: rhtasv1.Ingress{Enabled: ptr.To(false)},
					Monitoring: rhtasv1.MonitoringWithTLogConfig{
						MonitoringConfig: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
						TLog:             rhtasv1.TlogMonitoring{Enabled: ptr.To(false)},
					},
				},
				Status: rhtasv1.RekorStatus{
					Signer: rhtasv1.RekorSignerStatus{
						KeyRef:      &rhtasv1.SecretKeySelector{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "signer-key"}, Key: "private"},
						PasswordRef: &rhtasv1.SecretKeySelector{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "signer-key"}, Key: "password"},
					},
				},
			},
			spoke: &Rekor{
				ObjectMeta: metav1.ObjectMeta{Name: "rekor", Namespace: "default"},
				Status: RekorStatus{
					Signer: RekorSigner{
						KeyRef:      &SecretKeySelector{LocalObjectReference: LocalObjectReference{Name: "signer-key"}, Key: "private"},
						PasswordRef: &SecretKeySelector{LocalObjectReference: LocalObjectReference{Name: "signer-key"}, Key: "password"},
					},
				},
			},
		},
		{
			name: "KMS URI roundtrip",
			hub: &rhtasv1.Rekor{
				ObjectMeta: metav1.ObjectMeta{Name: "rekor", Namespace: "default"},
				Spec: rhtasv1.RekorSpec{
					Signer: rhtasv1.RekorSigner{
						Type: rhtasv1.SignerTypeKMS,
						Kms:  &rhtasv1.KMS{KeyResource: "openbao://rekor-key"},
					},
					Ingress: rhtasv1.Ingress{Enabled: ptr.To(false)},
					Monitoring: rhtasv1.MonitoringWithTLogConfig{
						MonitoringConfig: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
						TLog:             rhtasv1.TlogMonitoring{Enabled: ptr.To(false)},
					},
				},
			},
			spoke: &Rekor{
				ObjectMeta: metav1.ObjectMeta{Name: "rekor", Namespace: "default"},
				Spec: RekorSpec{
					Signer: RekorSigner{KMS: "openbao://rekor-key"},
				},
			},
		},
		{
			name: "sharding and search index",
			hub: &rhtasv1.Rekor{
				ObjectMeta: metav1.ObjectMeta{Name: "rekor", Namespace: "default"},
				Spec: rhtasv1.RekorSpec{
					Sharding: []rhtasv1.RekorLogRange{
						{TreeID: 100, TreeLength: 50000, EncodedPublicKey: "dGVzdA=="},
					},
					SearchIndex: rhtasv1.SearchIndex{Create: ptr.To(true)},
					Ingress:     rhtasv1.Ingress{Enabled: ptr.To(false)},
					Monitoring: rhtasv1.MonitoringWithTLogConfig{
						MonitoringConfig: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
						TLog:             rhtasv1.TlogMonitoring{Enabled: ptr.To(false)},
					},
				},
			},
			spoke: &Rekor{
				ObjectMeta: metav1.ObjectMeta{Name: "rekor", Namespace: "default"},
				Spec: RekorSpec{
					Sharding: []RekorLogRange{
						{TreeID: 100, TreeLength: 50000, EncodedPublicKey: "dGVzdA=="},
					},
					SearchIndex: SearchIndex{Create: ptr.To(true)},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name+"/v1_to_v1alpha1", func(t *testing.T) {
			gotSpoke := &Rekor{}
			if err := gotSpoke.ConvertFrom(tt.hub); err != nil {
				t.Fatalf("ConvertFrom failed: %v", err)
			}
			stripConversionData(gotSpoke)
			if !equality.Semantic.DeepEqual(tt.spoke, gotSpoke) {
				t.Errorf("mismatch (-want +got):\n%s", cmp.Diff(tt.spoke, gotSpoke))
			}
		})
		t.Run(tt.name+"/v1alpha1_to_v1", func(t *testing.T) {
			gotHub := &rhtasv1.Rekor{}
			if err := tt.spoke.ConvertTo(gotHub); err != nil {
				t.Fatalf("ConvertTo failed: %v", err)
			}
			migration.StripAll(gotHub)
			if !equality.Semantic.DeepEqual(tt.hub, gotHub) {
				t.Errorf("mismatch (-want +got):\n%s", cmp.Diff(tt.hub, gotHub))
			}
		})
	}
}

func TestRekorAuthRestorationRoundtrip(t *testing.T) {
	hub := &rhtasv1.Rekor{
		ObjectMeta: metav1.ObjectMeta{Name: "rekor", Namespace: "default"},
		Spec: rhtasv1.RekorSpec{
			Signer: rhtasv1.RekorSigner{
				Type: rhtasv1.SignerTypeKMS,
				Kms:  &rhtasv1.KMS{KeyResource: "openbao://rekor-key"},
			},
			Auth: &rhtasv1.Auth{
				Env: []core.EnvVar{
					{Name: "VAULT_ADDR", Value: "http://openbao:8200"},
					{Name: "VAULT_TOKEN", Value: "test-token"},
				},
			},
			Ingress: rhtasv1.Ingress{Enabled: ptr.To(false)},
			Monitoring: rhtasv1.MonitoringWithTLogConfig{
				MonitoringConfig: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
				TLog:             rhtasv1.TlogMonitoring{Enabled: ptr.To(false)},
			},
		},
	}

	spoke := &Rekor{}
	if err := spoke.ConvertFrom(hub); err != nil {
		t.Fatalf("ConvertFrom failed: %v", err)
	}

	gotHub := &rhtasv1.Rekor{}
	if err := spoke.ConvertTo(gotHub); err != nil {
		t.Fatalf("ConvertTo failed: %v", err)
	}

	if !equality.Semantic.DeepEqual(hub.Spec.Auth, gotHub.Spec.Auth) {
		t.Errorf("Auth not restored (-want +got):\n%s", cmp.Diff(hub.Spec.Auth, gotHub.Spec.Auth))
	}
	if gotHub.Spec.Signer.Type != rhtasv1.SignerTypeKMS {
		t.Errorf("Type: want %q, got %q", rhtasv1.SignerTypeKMS, gotHub.Spec.Signer.Type)
	}
	if gotHub.Spec.Signer.Kms == nil || gotHub.Spec.Signer.Kms.KeyResource != "openbao://rekor-key" {
		t.Errorf("Kms not restored: got %+v", gotHub.Spec.Signer.Kms)
	}
}

func TestFulcioConversionUnit(t *testing.T) {
	tests := []struct {
		name  string
		hub   *rhtasv1.Fulcio
		spoke *Fulcio
	}{
		{
			name: "OIDC issuers and certificate",
			hub: &rhtasv1.Fulcio{
				ObjectMeta: metav1.ObjectMeta{Name: "fulcio", Namespace: "default"},
				Spec: rhtasv1.FulcioSpec{
					Config: rhtasv1.FulcioConfig{
						OIDCIssuers: []rhtasv1.OIDCIssuer{
							{Issuer: "https://accounts.google.com", ClientID: "sigstore", Type: "email"},
							{Issuer: "https://token.actions.githubusercontent.com", ClientID: "sigstore", Type: "github-workflow", CIProvider: "github"},
						},
						MetaIssuers: []rhtasv1.OIDCIssuer{
							{Issuer: "https://oidc.eks.*.amazonaws.com/id/*", ClientID: "sigstore", Type: "kubernetes"},
						},
					},
					Signer: rhtasv1.FulcioSigner{
						Type: "file",
						CertificateChain: rhtasv1.FulcioCertificateChain{
							OrganizationName: "Red Hat",
							CommonName:       "fulcio.example.com",
						},
					},
					TrustedCA:  &rhtasv1.LocalObjectReference{Name: "ca-bundle"},
					Ingress:    rhtasv1.Ingress{Enabled: ptr.To(false)},
					Monitoring: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
				},
			},
			spoke: &Fulcio{
				ObjectMeta: metav1.ObjectMeta{Name: "fulcio", Namespace: "default"},
				Spec: FulcioSpec{
					Config: FulcioConfig{
						OIDCIssuers: []OIDCIssuer{
							{Issuer: "https://accounts.google.com", ClientID: "sigstore", Type: "email"},
							{Issuer: "https://token.actions.githubusercontent.com", ClientID: "sigstore", Type: "github-workflow", CIProvider: "github"},
						},
						MetaIssuers: []OIDCIssuer{
							{Issuer: "https://oidc.eks.*.amazonaws.com/id/*", ClientID: "sigstore", Type: "kubernetes"},
						},
					},
					Certificate: FulcioCert{
						OrganizationName: "Red Hat",
						CommonName:       "fulcio.example.com",
					},
					TrustedCA: &LocalObjectReference{Name: "ca-bundle"},
				},
			},
		},
		{
			name: "fully populated status",
			hub: &rhtasv1.Fulcio{
				ObjectMeta: metav1.ObjectMeta{Name: "fulcio", Namespace: "ns"},
				Spec: rhtasv1.FulcioSpec{
					Signer:     rhtasv1.FulcioSigner{Type: "file"},
					Ingress:    rhtasv1.Ingress{Enabled: ptr.To(false)},
					Monitoring: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
				},
				Status: rhtasv1.FulcioStatus{
					ServerConfigRef: &rhtasv1.LocalObjectReference{Name: "fulcio-config"},
					URL:             "https://fulcio.rhtas.example.com",
					Certificate: &rhtasv1.FulcioCertStatus{
						PrivateKeyRef:         &rhtasv1.SecretKeySelector{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "fulcio-keys"}, Key: "private"},
						PrivateKeyPasswordRef: &rhtasv1.SecretKeySelector{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "fulcio-keys"}, Key: "password"},
						CARef:                 &rhtasv1.SecretKeySelector{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "fulcio-keys"}, Key: "cert"},
					},
					Conditions: []metav1.Condition{
						{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Deployed", Message: "all good"},
					},
				},
			},
			spoke: &Fulcio{
				ObjectMeta: metav1.ObjectMeta{Name: "fulcio", Namespace: "ns"},
				Status: FulcioStatus{
					ServerConfigRef: &LocalObjectReference{Name: "fulcio-config"},
					Url:             "https://fulcio.rhtas.example.com",
					Certificate: &FulcioCert{
						PrivateKeyRef:         &SecretKeySelector{LocalObjectReference: LocalObjectReference{Name: "fulcio-keys"}, Key: "private"},
						PrivateKeyPasswordRef: &SecretKeySelector{LocalObjectReference: LocalObjectReference{Name: "fulcio-keys"}, Key: "password"},
						CARef:                 &SecretKeySelector{LocalObjectReference: LocalObjectReference{Name: "fulcio-keys"}, Key: "cert"},
					},
					Conditions: []metav1.Condition{
						{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Deployed", Message: "all good"},
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name+"/v1_to_v1alpha1", func(t *testing.T) {
			gotSpoke := &Fulcio{}
			if err := gotSpoke.ConvertFrom(tt.hub); err != nil {
				t.Fatalf("ConvertFrom failed: %v", err)
			}
			stripConversionData(gotSpoke)
			if !equality.Semantic.DeepEqual(tt.spoke, gotSpoke) {
				t.Errorf("mismatch (-want +got):\n%s", cmp.Diff(tt.spoke, gotSpoke))
			}
		})
		t.Run(tt.name+"/v1alpha1_to_v1", func(t *testing.T) {
			gotHub := &rhtasv1.Fulcio{}
			if err := tt.spoke.ConvertTo(gotHub); err != nil {
				t.Fatalf("ConvertTo failed: %v", err)
			}
			if !equality.Semantic.DeepEqual(tt.hub, gotHub) {
				t.Errorf("mismatch (-want +got):\n%s", cmp.Diff(tt.hub, gotHub))
			}
		})
	}

	t.Run("KMS signer roundtrip preserves Kms and Auth", func(t *testing.T) {
		hub := &rhtasv1.Fulcio{
			ObjectMeta: metav1.ObjectMeta{Name: "fulcio-kms", Namespace: "default"},
			Spec: rhtasv1.FulcioSpec{
				Signer: rhtasv1.FulcioSigner{
					Type: rhtasv1.SignerTypeKMS,
					CertificateChain: rhtasv1.FulcioCertificateChain{
						CertificateChainRef: &rhtasv1.SecretKeySelector{
							LocalObjectReference: rhtasv1.LocalObjectReference{Name: "cert-chain"},
							Key:                  "cert",
						},
					},
					Kms: &rhtasv1.KMS{
						KeyResource: "gcpkms://projects/p/locations/l/keyRings/kr/cryptoKeys/k",
					},
				},
				Auth: &rhtasv1.Auth{
					Env: []core.EnvVar{
						{Name: "GOOGLE_APPLICATION_CREDENTIALS", Value: "/var/run/gcp/creds.json"},
					},
					SecretMount: []rhtasv1.SecretKeySelector{
						{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "gcp-creds"}, Key: "credentials.json"},
					},
				},
				Ingress:    rhtasv1.Ingress{Enabled: ptr.To(false)},
				Monitoring: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
			},
		}

		spoke := &Fulcio{}
		if err := spoke.ConvertFrom(hub); err != nil {
			t.Fatalf("ConvertFrom failed: %v", err)
		}

		gotHub := &rhtasv1.Fulcio{}
		if err := spoke.ConvertTo(gotHub); err != nil {
			t.Fatalf("ConvertTo failed: %v", err)
		}

		if !equality.Semantic.DeepEqual(hub, gotHub) {
			t.Errorf("KMS fields lost during round-trip (-want +got):\n%s", cmp.Diff(hub, gotHub))
		}
	})
}

func TestTrillianConversionUnit(t *testing.T) {
	tests := []struct {
		name  string
		hub   *rhtasv1.Trillian
		spoke *Trillian
	}{
		{
			name: "database with TLS and auth",
			hub: &rhtasv1.Trillian{
				ObjectMeta: metav1.ObjectMeta{Name: "trillian", Namespace: "default"},
				Spec: rhtasv1.TrillianSpec{
					Db: rhtasv1.TrillianDB{
						Create:   ptr.To(true),
						Provider: "mysql",
						Pvc: rhtasv1.Pvc{
							Size:   ptr.To(resource.MustParse("5Gi")),
							Retain: ptr.To(true),
						},
						TLS: rhtasv1.TLS{
							PrivateKeyRef: &rhtasv1.SecretKeySelector{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "db-tls"}, Key: "tls.key"},
							CertRef:       &rhtasv1.SecretKeySelector{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "db-tls"}, Key: "tls.crt"},
						},
					},
					MaxRecvMessageSize: ptr.To[int64](153600),
					Monitoring:         rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
				},
			},
			spoke: &Trillian{
				ObjectMeta: metav1.ObjectMeta{Name: "trillian", Namespace: "default"},
				Spec: TrillianSpec{
					Db: TrillianDB{
						Create:   ptr.To(true),
						Provider: "mysql",
						Pvc: Pvc{
							Size:   ptr.To(resource.MustParse("5Gi")),
							Retain: ptr.To(true),
						},
						TLS: TLS{
							PrivateKeyRef: &SecretKeySelector{LocalObjectReference: LocalObjectReference{Name: "db-tls"}, Key: "tls.key"},
							CertRef:       &SecretKeySelector{LocalObjectReference: LocalObjectReference{Name: "db-tls"}, Key: "tls.crt"},
						},
					},
					MaxRecvMessageSize: ptr.To[int64](153600),
				},
			},
		},
		{
			name: "fully populated status",
			hub: &rhtasv1.Trillian{
				ObjectMeta: metav1.ObjectMeta{Name: "trillian", Namespace: "default"},
				Spec: rhtasv1.TrillianSpec{
					Monitoring: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
				},
				Status: rhtasv1.TrillianStatus{
					Db: rhtasv1.TrillianDBStatus{
						PvcName:           "trillian-db",
						DatabaseSecretRef: &rhtasv1.LocalObjectReference{Name: "db-credentials"},
						TLS: rhtasv1.TLS{
							CertRef:       &rhtasv1.SecretKeySelector{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "db-tls"}, Key: "tls.crt"},
							PrivateKeyRef: &rhtasv1.SecretKeySelector{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "db-tls"}, Key: "tls.key"},
						},
					},
					LogServer: rhtasv1.TrillianServiceStatus{
						TLS: rhtasv1.TLS{
							CertRef:       &rhtasv1.SecretKeySelector{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "server-tls"}, Key: "tls.crt"},
							PrivateKeyRef: &rhtasv1.SecretKeySelector{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "server-tls"}, Key: "tls.key"},
						},
					},
					LogSigner: rhtasv1.TrillianServiceStatus{
						TLS: rhtasv1.TLS{
							CertRef:       &rhtasv1.SecretKeySelector{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "signer-tls"}, Key: "tls.crt"},
							PrivateKeyRef: &rhtasv1.SecretKeySelector{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "signer-tls"}, Key: "tls.key"},
						},
					},
				},
			},
			spoke: &Trillian{
				ObjectMeta: metav1.ObjectMeta{Name: "trillian", Namespace: "default"},
				Status: TrillianStatus{
					Db: TrillianDB{
						Pvc:               Pvc{Name: "trillian-db"},
						DatabaseSecretRef: &LocalObjectReference{Name: "db-credentials"},
						TLS: TLS{
							CertRef:       &SecretKeySelector{LocalObjectReference: LocalObjectReference{Name: "db-tls"}, Key: "tls.crt"},
							PrivateKeyRef: &SecretKeySelector{LocalObjectReference: LocalObjectReference{Name: "db-tls"}, Key: "tls.key"},
						},
					},
					LogServer: TrillianLogServer{
						TLS: TLS{
							CertRef:       &SecretKeySelector{LocalObjectReference: LocalObjectReference{Name: "server-tls"}, Key: "tls.crt"},
							PrivateKeyRef: &SecretKeySelector{LocalObjectReference: LocalObjectReference{Name: "server-tls"}, Key: "tls.key"},
						},
					},
					LogSigner: TrillianLogSigner{
						TLS: TLS{
							CertRef:       &SecretKeySelector{LocalObjectReference: LocalObjectReference{Name: "signer-tls"}, Key: "tls.crt"},
							PrivateKeyRef: &SecretKeySelector{LocalObjectReference: LocalObjectReference{Name: "signer-tls"}, Key: "tls.key"},
						},
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name+"/v1_to_v1alpha1", func(t *testing.T) {
			gotSpoke := &Trillian{}
			if err := gotSpoke.ConvertFrom(tt.hub); err != nil {
				t.Fatalf("ConvertFrom failed: %v", err)
			}
			stripConversionData(gotSpoke)
			if !equality.Semantic.DeepEqual(tt.spoke, gotSpoke) {
				t.Errorf("mismatch (-want +got):\n%s", cmp.Diff(tt.spoke, gotSpoke))
			}
		})
		t.Run(tt.name+"/v1alpha1_to_v1", func(t *testing.T) {
			gotHub := &rhtasv1.Trillian{}
			if err := tt.spoke.ConvertTo(gotHub); err != nil {
				t.Fatalf("ConvertTo failed: %v", err)
			}
			if !equality.Semantic.DeepEqual(tt.hub, gotHub) {
				t.Errorf("mismatch (-want +got):\n%s", cmp.Diff(tt.hub, gotHub))
			}
		})
	}
}

func TestTufConversionUnit(t *testing.T) {
	tests := []struct {
		name  string
		hub   *rhtasv1.Tuf
		spoke *Tuf
	}{
		{
			name: "keys and service references",
			hub: &rhtasv1.Tuf{
				ObjectMeta: metav1.ObjectMeta{Name: "tuf", Namespace: "default"},
				Spec: rhtasv1.TufSpec{
					Port: 80,
					Ctlog: []rhtasv1.TrustRootBinding{{
						ServiceReference: rhtasv1.ServiceReference{URL: "http://ctlog:6963/trusted-artifact-signer"},
						TargetName:       rhtasv1.TufKeyCTFE,
					}},
					Fulcio: []rhtasv1.TrustRootBindingWithOIDC{{
						TrustRootBinding: rhtasv1.TrustRootBinding{
							ServiceReference: rhtasv1.ServiceReference{URL: "http://fulcio:5554"},
							TargetName:       rhtasv1.TufKeyFulcio,
						},
					}},
					Rekor: []rhtasv1.TrustRootBinding{{
						ServiceReference: rhtasv1.ServiceReference{URL: "http://rekor:3000"},
						TargetName:       rhtasv1.TufKeyRekor,
					}},
					Ingress: rhtasv1.Ingress{Enabled: ptr.To(false)},
				},
			},
			spoke: &Tuf{
				ObjectMeta: metav1.ObjectMeta{Name: "tuf", Namespace: "default"},
				Spec: TufSpec{
					Port: 80,
					Keys: []TufKey{
						{Name: "rekor.pub"},
						{Name: "ctfe.pub"},
						{Name: "fulcio_v1.crt.pem"},
					},
					Ctlog:  CtlogService{Address: "http://ctlog", Port: ptr.To(int32(6963)), Prefix: "trusted-artifact-signer"},
					Fulcio: FulcioService{Address: "http://fulcio", Port: ptr.To(int32(5554))},
					Rekor:  RekorService{Address: "http://rekor", Port: ptr.To(int32(3000))},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name+"/v1_to_v1alpha1", func(t *testing.T) {
			gotSpoke := &Tuf{}
			if err := gotSpoke.ConvertFrom(tt.hub); err != nil {
				t.Fatalf("ConvertFrom failed: %v", err)
			}
			stripConversionData(gotSpoke)
			if !equality.Semantic.DeepEqual(tt.spoke, gotSpoke) {
				t.Errorf("mismatch (-want +got):\n%s", cmp.Diff(tt.spoke, gotSpoke))
			}
		})
		t.Run(tt.name+"/v1alpha1_to_v1", func(t *testing.T) {
			gotHub := &rhtasv1.Tuf{}
			if err := tt.spoke.ConvertTo(gotHub); err != nil {
				t.Fatalf("ConvertTo failed: %v", err)
			}
			if !equality.Semantic.DeepEqual(tt.hub, gotHub) {
				t.Errorf("mismatch (-want +got):\n%s", cmp.Diff(tt.hub, gotHub))
			}
		})
	}
}

// TestTufCustomTargetNameRoundTrip ensures both directions match by TargetName:
// hub→spoke populates the alpha slot from the legacy-named binding (not index 0),
// and spoke→hub merges annotation fields only onto the same-named binding.
func TestTufCustomTargetNameRoundTrip(t *testing.T) {
	start := metav1.NewTime(time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC))
	end := metav1.NewTime(time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC))
	hub := &rhtasv1.Tuf{
		ObjectMeta: metav1.ObjectMeta{Name: "tuf", Namespace: "default"},
		Spec: rhtasv1.TufSpec{
			Port: 80,
			// Custom bindings first so index-[0] conversion would pick the wrong
			// key; hub→spoke must select the legacy TargetName by name.
			Ctlog: []rhtasv1.TrustRootBinding{
				{
					ServiceReference: rhtasv1.ServiceReference{URL: "http://ctlog-extra:6963/extra"},
					TargetName:       "custom-ctfe.pub",
					ValidFor:         &rhtasv1.ValidFor{Start: &start},
				},
				{
					ServiceReference: rhtasv1.ServiceReference{
						Ref: &rhtasv1.ServiceReferenceRef{Name: "ctlog", Namespace: "default"},
					},
					TargetName: rhtasv1.TufKeyCTFE,
					ValidFor:   &rhtasv1.ValidFor{Start: &start, End: &end},
				},
			},
			Fulcio: []rhtasv1.TrustRootBindingWithOIDC{
				{
					TrustRootBinding: rhtasv1.TrustRootBinding{
						ServiceReference: rhtasv1.ServiceReference{URL: "http://fulcio-extra:5554"},
						TargetName:       "custom-fulcio.crt.pem",
					},
					OIDCIssuers: []string{"https://extra-oidc.example.com"},
				},
				{
					TrustRootBinding: rhtasv1.TrustRootBinding{
						ServiceReference: rhtasv1.ServiceReference{
							Ref: &rhtasv1.ServiceReferenceRef{Name: "fulcio", Namespace: "default"},
						},
						TargetName: rhtasv1.TufKeyFulcio,
						ValidFor:   &rhtasv1.ValidFor{Start: &start},
					},
					OIDCIssuers: []string{"https://oidc.example.com"},
				},
			},
			Rekor: []rhtasv1.TrustRootBinding{
				{
					ServiceReference: rhtasv1.ServiceReference{URL: "http://rekor-extra:3000"},
					TargetName:       "custom-rekor.pub",
				},
				{
					ServiceReference: rhtasv1.ServiceReference{
						Ref: &rhtasv1.ServiceReferenceRef{Name: "rekor", Namespace: "default"},
					},
					TargetName: rhtasv1.TufKeyRekor,
					ValidFor:   &rhtasv1.ValidFor{End: &end},
				},
			},
			Tsa: []rhtasv1.TrustRootBinding{
				{
					ServiceReference: rhtasv1.ServiceReference{URL: "http://tsa-extra:3000"},
					TargetName:       "custom-tsa.pem",
				},
				{
					ServiceReference: rhtasv1.ServiceReference{
						Ref: &rhtasv1.ServiceReferenceRef{Name: "tsa", Namespace: "default"},
					},
					TargetName: rhtasv1.TufKeyTSA,
				},
			},
			Ingress: rhtasv1.Ingress{Enabled: ptr.To(false)},
		},
	}

	spoke := &Tuf{}
	if err := spoke.ConvertFrom(hub); err != nil {
		t.Fatalf("ConvertFrom failed: %v", err)
	}
	got := &rhtasv1.Tuf{}
	if err := spoke.ConvertTo(got); err != nil {
		t.Fatalf("ConvertTo failed: %v", err)
	}
	if !equality.Semantic.DeepEqual(hub.Spec.Ctlog, got.Spec.Ctlog) {
		t.Errorf("Ctlog mismatch (-want +got):\n%s", cmp.Diff(hub.Spec.Ctlog, got.Spec.Ctlog))
	}
	if !equality.Semantic.DeepEqual(hub.Spec.Rekor, got.Spec.Rekor) {
		t.Errorf("Rekor mismatch (-want +got):\n%s", cmp.Diff(hub.Spec.Rekor, got.Spec.Rekor))
	}
	if !equality.Semantic.DeepEqual(hub.Spec.Fulcio, got.Spec.Fulcio) {
		t.Errorf("Fulcio mismatch (-want +got):\n%s", cmp.Diff(hub.Spec.Fulcio, got.Spec.Fulcio))
	}
	if !equality.Semantic.DeepEqual(hub.Spec.Tsa, got.Spec.Tsa) {
		t.Errorf("Tsa mismatch (-want +got):\n%s", cmp.Diff(hub.Spec.Tsa, got.Spec.Tsa))
	}
}

func TestTimestampAuthorityConversionUnit(t *testing.T) {
	tests := []struct {
		name  string
		hub   *rhtasv1.TimestampAuthority
		spoke *TimestampAuthority
	}{
		{
			name: "fully populated status",
			hub: &rhtasv1.TimestampAuthority{
				ObjectMeta: metav1.ObjectMeta{Name: "tsa", Namespace: "ns"},
				Spec: rhtasv1.TimestampAuthoritySpec{
					Signer:        rhtasv1.TimestampAuthoritySigner{Type: rhtasv1.SignerTypeFile},
					Ingress:       rhtasv1.Ingress{Enabled: ptr.To(false)},
					Monitoring:    rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
					NTPMonitoring: rhtasv1.NTPMonitoring{Enabled: ptr.To(false)},
				},
				Status: rhtasv1.TimestampAuthorityStatus{
					URL: "https://tsa.rhtas.example.com/api/v1/timestamp",
					Signer: &rhtasv1.TimestampAuthoritySignerStatus{
						CertificateChainRef: &rhtasv1.SecretKeySelector{
							LocalObjectReference: rhtasv1.LocalObjectReference{Name: "tsa-chain-secret"},
							Key:                  "chain.pem",
						},
						FileSigner: &rhtasv1.FileSignerStatus{
							PrivateKeyRef: &rhtasv1.SecretKeySelector{
								LocalObjectReference: rhtasv1.LocalObjectReference{Name: "tsa-signer-secret"},
								Key:                  "private.key",
							},
							PasswordRef: &rhtasv1.SecretKeySelector{
								LocalObjectReference: rhtasv1.LocalObjectReference{Name: "tsa-signer-secret"},
								Key:                  "password",
							},
						},
					},
					NtpConfigRef: &rhtasv1.LocalObjectReference{Name: "ntp-config-map"},
					Conditions: []metav1.Condition{
						{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Deployed", Message: "all good"},
					},
				},
			},
			spoke: &TimestampAuthority{
				ObjectMeta: metav1.ObjectMeta{Name: "tsa", Namespace: "ns"},
				Status: TimestampAuthorityStatus{
					Url: "https://tsa.rhtas.example.com",
					Signer: &TimestampAuthoritySigner{
						CertificateChain: CertificateChain{
							CertificateChainRef: &SecretKeySelector{
								LocalObjectReference: LocalObjectReference{Name: "tsa-chain-secret"},
								Key:                  "chain.pem",
							},
						},
						File: &File{
							PrivateKeyRef: &SecretKeySelector{
								LocalObjectReference: LocalObjectReference{Name: "tsa-signer-secret"},
								Key:                  "private.key",
							},
							PasswordRef: &SecretKeySelector{
								LocalObjectReference: LocalObjectReference{Name: "tsa-signer-secret"},
								Key:                  "password",
							},
						},
					},
					NTPMonitoring: &NTPMonitoring{
						Config: &NtpMonitoringConfig{
							NtpConfigRef: &LocalObjectReference{Name: "ntp-config-map"},
						},
					},
					Conditions: []metav1.Condition{
						{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Deployed", Message: "all good"},
					},
				},
			},
		},
		{
			name: "KMS signer with auth",
			hub: &rhtasv1.TimestampAuthority{
				ObjectMeta: metav1.ObjectMeta{Name: "tsa", Namespace: "default"},
				Spec: rhtasv1.TimestampAuthoritySpec{
					Signer: rhtasv1.TimestampAuthoritySigner{
						Type: rhtasv1.SignerTypeKMS,
						CertificateChain: rhtasv1.CertificateChain{
							CertificateChainRef: &rhtasv1.SecretKeySelector{
								LocalObjectReference: rhtasv1.LocalObjectReference{Name: "tsa-chain"},
								Key:                  "chain.pem",
							},
						},
						Kms: &rhtasv1.KMS{
							KeyResource: "gcpkms://projects/p/locations/l/keyRings/kr/cryptoKeys/k/cryptoKeyVersions/1",
						},
					},
					Auth: &rhtasv1.Auth{
						SecretMount: []rhtasv1.SecretKeySelector{
							{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "gcp-creds"}, Key: "credentials.json"},
						},
					},
					Ingress:    rhtasv1.Ingress{Enabled: ptr.To(false)},
					Monitoring: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
					NTPMonitoring: rhtasv1.NTPMonitoring{
						Enabled: ptr.To(true),
					},
				},
			},
			spoke: &TimestampAuthority{
				ObjectMeta: metav1.ObjectMeta{Name: "tsa", Namespace: "default"},
				Spec: TimestampAuthoritySpec{
					Signer: TimestampAuthoritySigner{
						CertificateChain: CertificateChain{
							CertificateChainRef: &SecretKeySelector{
								LocalObjectReference: LocalObjectReference{Name: "tsa-chain"},
								Key:                  "chain.pem",
							},
						},
						Kms: &KMS{
							KeyResource: "gcpkms://projects/p/locations/l/keyRings/kr/cryptoKeys/k/cryptoKeyVersions/1",
							Auth: &Auth{
								SecretMount: []SecretKeySelector{
									{LocalObjectReference: LocalObjectReference{Name: "gcp-creds"}, Key: "credentials.json"},
								},
							},
						},
					},
					NTPMonitoring: NTPMonitoring{
						Enabled: true,
					},
				},
			},
		},
		{
			name: "Tink signer with auth",
			hub: &rhtasv1.TimestampAuthority{
				ObjectMeta: metav1.ObjectMeta{Name: "tsa-tink", Namespace: "default"},
				Spec: rhtasv1.TimestampAuthoritySpec{
					Signer: rhtasv1.TimestampAuthoritySigner{
						Type: rhtasv1.SignerTypeTink,
						CertificateChain: rhtasv1.CertificateChain{
							CertificateChainRef: &rhtasv1.SecretKeySelector{
								LocalObjectReference: rhtasv1.LocalObjectReference{Name: "tsa-chain"},
								Key:                  "chain.pem",
							},
						},
						Tink: &rhtasv1.Tink{
							KeyResource: "gcp-kms://projects/p/locations/l/keyRings/kr/cryptoKeys/k",
							KeysetRef: rhtasv1.SecretKeySelector{
								LocalObjectReference: rhtasv1.LocalObjectReference{Name: "tink-keyset"},
								Key:                  "keyset.json",
							},
						},
					},
					Auth: &rhtasv1.Auth{
						Env: []core.EnvVar{
							{Name: "GOOGLE_APPLICATION_CREDENTIALS", Value: "/var/run/secrets/gcp/creds.json"},
						},
					},
					Ingress:    rhtasv1.Ingress{Enabled: ptr.To(false)},
					Monitoring: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
					NTPMonitoring: rhtasv1.NTPMonitoring{
						Enabled: ptr.To(true),
					},
				},
			},
			spoke: &TimestampAuthority{
				ObjectMeta: metav1.ObjectMeta{Name: "tsa-tink", Namespace: "default"},
				Spec: TimestampAuthoritySpec{
					Signer: TimestampAuthoritySigner{
						CertificateChain: CertificateChain{
							CertificateChainRef: &SecretKeySelector{
								LocalObjectReference: LocalObjectReference{Name: "tsa-chain"},
								Key:                  "chain.pem",
							},
						},
						Tink: &Tink{
							KeyResource: "gcp-kms://projects/p/locations/l/keyRings/kr/cryptoKeys/k",
							KeysetRef: &SecretKeySelector{
								LocalObjectReference: LocalObjectReference{Name: "tink-keyset"},
								Key:                  "keyset.json",
							},
							Auth: &Auth{
								Env: []core.EnvVar{
									{Name: "GOOGLE_APPLICATION_CREDENTIALS", Value: "/var/run/secrets/gcp/creds.json"},
								},
							},
						},
					},
					NTPMonitoring: NTPMonitoring{
						Enabled: true,
					},
				},
			},
		},
		{
			name: "KMS signer without auth",
			hub: &rhtasv1.TimestampAuthority{
				ObjectMeta: metav1.ObjectMeta{Name: "tsa-no-auth", Namespace: "default"},
				Spec: rhtasv1.TimestampAuthoritySpec{
					Signer: rhtasv1.TimestampAuthoritySigner{
						Type: rhtasv1.SignerTypeKMS,
						CertificateChain: rhtasv1.CertificateChain{
							CertificateChainRef: &rhtasv1.SecretKeySelector{
								LocalObjectReference: rhtasv1.LocalObjectReference{Name: "tsa-chain"},
								Key:                  "chain.pem",
							},
						},
						Kms: &rhtasv1.KMS{
							KeyResource: "awskms://arn:aws:kms:us-east-1:123456789:key/abcd",
						},
					},
					Ingress:    rhtasv1.Ingress{Enabled: ptr.To(false)},
					Monitoring: rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
					NTPMonitoring: rhtasv1.NTPMonitoring{
						Enabled: ptr.To(true),
					},
				},
			},
			spoke: &TimestampAuthority{
				ObjectMeta: metav1.ObjectMeta{Name: "tsa-no-auth", Namespace: "default"},
				Spec: TimestampAuthoritySpec{
					Signer: TimestampAuthoritySigner{
						CertificateChain: CertificateChain{
							CertificateChainRef: &SecretKeySelector{
								LocalObjectReference: LocalObjectReference{Name: "tsa-chain"},
								Key:                  "chain.pem",
							},
						},
						Kms: &KMS{
							KeyResource: "awskms://arn:aws:kms:us-east-1:123456789:key/abcd",
						},
					},
					NTPMonitoring: NTPMonitoring{
						Enabled: true,
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name+"/v1_to_v1alpha1", func(t *testing.T) {
			gotSpoke := &TimestampAuthority{}
			if err := gotSpoke.ConvertFrom(tt.hub); err != nil {
				t.Fatalf("ConvertFrom failed: %v", err)
			}
			stripConversionData(gotSpoke)
			if !equality.Semantic.DeepEqual(tt.spoke, gotSpoke) {
				t.Errorf("mismatch (-want +got):\n%s", cmp.Diff(tt.spoke, gotSpoke))
			}
		})
		t.Run(tt.name+"/v1alpha1_to_v1", func(t *testing.T) {
			gotHub := &rhtasv1.TimestampAuthority{}
			if err := tt.spoke.ConvertTo(gotHub); err != nil {
				t.Fatalf("ConvertTo failed: %v", err)
			}
			if !equality.Semantic.DeepEqual(tt.hub, gotHub) {
				t.Errorf("mismatch (-want +got):\n%s", cmp.Diff(tt.hub, gotHub))
			}
		})
	}

	t.Run("auth without signer round-trip (with restore from annotation)", func(t *testing.T) {
		hub := &rhtasv1.TimestampAuthority{
			ObjectMeta: metav1.ObjectMeta{Name: "tsa-auth-only", Namespace: "default"},
			Spec: rhtasv1.TimestampAuthoritySpec{
				Signer: rhtasv1.TimestampAuthoritySigner{
					Type: rhtasv1.SignerTypeFile,
					CertificateChain: rhtasv1.CertificateChain{
						CertificateChainRef: &rhtasv1.SecretKeySelector{
							LocalObjectReference: rhtasv1.LocalObjectReference{Name: "tsa-chain"},
							Key:                  "chain.pem",
						},
					},
				},
				Auth: &rhtasv1.Auth{
					Env: []core.EnvVar{
						{Name: "NO_KMS_CREDS", Value: "/var/run/secrets/gcp/creds.json"},
					},
					SecretMount: []rhtasv1.SecretKeySelector{
						{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "gcp-creds"}, Key: "credentials.json"},
					},
				},
				Ingress:       rhtasv1.Ingress{Enabled: ptr.To(false)},
				Monitoring:    rhtasv1.MonitoringConfig{Metrics: rhtasv1.MetricsConfig{Enabled: ptr.To(false)}, ServiceMonitor: rhtasv1.ServiceMonitorConfig{Enabled: ptr.To(false)}},
				NTPMonitoring: rhtasv1.NTPMonitoring{Enabled: ptr.To(false)},
			},
		}

		spoke := &TimestampAuthority{}
		if err := spoke.ConvertFrom(hub); err != nil {
			t.Fatalf("ConvertFrom failed: %v", err)
		}

		gotHub := &rhtasv1.TimestampAuthority{}
		if err := spoke.ConvertTo(gotHub); err != nil {
			t.Fatalf("ConvertTo failed: %v", err)
		}

		if !equality.Semantic.DeepEqual(hub, gotHub) {
			t.Errorf("auth lost during round-trip (-want +got):\n%s", cmp.Diff(hub, gotHub))
		}
	})
}
