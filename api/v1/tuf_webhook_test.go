package v1

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	. "github.com/onsi/gomega"
	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

func TestTufDefaulterLegacyTargetNames(t *testing.T) {
	binding := TrustRootBinding{ServiceReference: ServiceReference{Ref: &ServiceReferenceRef{Name: "prod", Namespace: "tas"}}}
	legacy := &Tuf{
		Spec: TufSpec{
			Ctlog:  []TrustRootBinding{binding},
			Fulcio: []TrustRootBindingWithOIDC{{TrustRootBinding: binding}},
			Rekor:  []TrustRootBinding{binding},
			Tsa:    []TrustRootBinding{binding},
		},
	}
	defaulter := &TufDefaulter{}
	start := metav1.NewTime(time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))

	t.Run("create uses reference-based names", func(t *testing.T) {
		g := NewWithT(t)
		ctx := defaultingContext(t, admissionv1.Create, nil)
		obj := legacy.DeepCopy()
		g.Expect(defaulter.Default(ctx, obj)).To(Succeed())
		g.Expect(obj.Spec.Rekor[0].TargetName).To(Equal("rekor-prod.pub"))
		g.Expect(obj.Spec.Ctlog[0].TargetName).To(Equal("ctfe-prod.pub"))
		g.Expect(obj.Spec.Fulcio[0].TargetName).To(Equal("fulcio_v1.crt-prod.pem"))
		g.Expect(obj.Spec.Tsa[0].TargetName).To(Equal("tsa.certchain-prod.pem"))
	})

	for _, tc := range []struct {
		name      string
		edit      func(previous, obj *Tuf)
		wantRekor []string
	}{
		{
			name:      "upgrade preserves legacy names",
			wantRekor: []string{TufKeyRekor},
		},
		{
			name: "clearing a stored legacy name uses the regular default",
			edit: func(previous, _ *Tuf) {
				previous.Spec.Rekor[0].TargetName = TufKeyRekor
			},
			wantRekor: []string{"rekor-prod.pub"},
		},
		{
			name: "setting only the expiry on upgrade preserves the legacy name",
			edit: func(_, obj *Tuf) {
				end := metav1.Now()
				obj.Spec.Rekor[0].ValidFor = &ValidFor{End: &end}
			},
			wantRekor: []string{TufKeyRekor},
		},
		{
			name: "setting a start on upgrade preserves the legacy name",
			edit: func(_, obj *Tuf) {
				obj.Spec.Rekor[0].ValidFor = &ValidFor{Start: &start}
			},
			wantRekor: []string{TufKeyRekor},
		},
		{
			name: "removing a validity window from an unnamed binding preserves the legacy name",
			edit: func(previous, _ *Tuf) {
				previous.Spec.Rekor[0].ValidFor = &ValidFor{Start: &start}
			},
			wantRekor: []string{TufKeyRekor},
		},
		{
			name: "adding a Rekor binding before the legacy binding preserves its name",
			edit: func(_, obj *Tuf) {
				added := TrustRootBinding{ServiceReference: ServiceReference{Ref: &ServiceReferenceRef{Name: "staging", Namespace: "tas"}}}
				obj.Spec.Rekor = append([]TrustRootBinding{added}, obj.Spec.Rekor...)
			},
			wantRekor: []string{"rekor-staging.pub", TufKeyRekor},
		},
		{
			name: "a new Rekor binding with a start gets a dated name",
			edit: func(previous, obj *Tuf) {
				previous.Spec.Rekor = nil
				obj.Spec.Rekor[0].ValidFor = &ValidFor{Start: &start}
			},
			wantRekor: []string{"rekor-prod-2026-12-02t0000z.pub"},
		},
		{
			name: "explicit target name wins",
			edit: func(_, obj *Tuf) {
				obj.Spec.Rekor[0].TargetName = "custom.pub"
			},
			wantRekor: []string{"custom.pub"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := NewWithT(t)
			previous, obj := legacy.DeepCopy(), legacy.DeepCopy()
			if tc.edit != nil {
				tc.edit(previous, obj)
			}
			ctx := defaultingContext(t, admissionv1.Update, previous)
			g.Expect(defaulter.Default(ctx, obj)).To(Succeed())
			rekorNames := make([]string, 0, len(obj.Spec.Rekor))
			for _, binding := range obj.Spec.Rekor {
				rekorNames = append(rekorNames, binding.TargetName)
			}
			g.Expect(rekorNames).To(Equal(tc.wantRekor))
			g.Expect(obj.Spec.Ctlog[0].TargetName).To(Equal(TufKeyCTFE))
			g.Expect(obj.Spec.Fulcio[0].TargetName).To(Equal(TufKeyFulcio))
			g.Expect(obj.Spec.Tsa[0].TargetName).To(Equal(TufKeyTSA))
		})
	}
}

func TestLegacyTargetNamesWithoutServiceReferences(t *testing.T) {
	g := NewWithT(t)
	previous := &TufSpec{
		Ctlog:  []TrustRootBinding{{ServiceReference: ServiceReference{URL: "https://ctlog.example.com/log"}}},
		Fulcio: []TrustRootBindingWithOIDC{{}},
		Rekor: []TrustRootBinding{{SecretRef: &SecretKeySelector{
			LocalObjectReference: LocalObjectReference{Name: "rekor-key"},
			Key:                  "public",
		}}},
	}
	spec := previous.DeepCopy()
	spec.setLegacyTargetNames(previous)
	g.Expect(spec.Ctlog[0].TargetName).To(Equal(TufKeyCTFE))
	g.Expect(spec.Fulcio[0].TargetName).To(Equal(TufKeyFulcio))
	g.Expect(spec.Rekor[0].TargetName).To(Equal(TufKeyRekor))
}

func defaultingContext(t *testing.T, operation admissionv1.Operation, previous any) context.Context {
	t.Helper()
	req := admissionv1.AdmissionRequest{Operation: operation}
	if previous != nil {
		raw, err := json.Marshal(previous)
		NewWithT(t).Expect(err).To(Succeed())
		req.OldObject = runtime.RawExtension{Raw: raw}
	}
	return admission.NewContextWithRequest(t.Context(), admission.Request{AdmissionRequest: req})
}
