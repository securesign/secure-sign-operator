package v1

import (
	"context"
	"time"

	admissionv1 "k8s.io/api/admission/v1"
	k8sresource "k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

const defaultTufKeySecret = "tuf-root-keys"

func (s *TufSpec) SetDefaults() {
	s.PodRequirements.SetDefaults()
	s.PodExtensions.SetDefaults()
	s.Ingress.SetDefaults()
	setDefault(&s.Port, int32(80))
	if s.RootKeySecretRef == nil {
		s.RootKeySecretRef = &LocalObjectReference{Name: defaultTufKeySecret}
	}
	if s.Pvc.Size == nil {
		s.Pvc.Size = ptr.To(k8sresource.MustParse("100Mi"))
	}
	s.Pvc.SetDefaults()
}

// setMetadataDefaults runs at admission so changes are persisted in the owning resource.
func (s *TufSpec) setMetadataDefaults(ctx context.Context) {
	req, _ := admission.RequestFromContext(ctx)
	// A patch to the converted v1 object can drop legacy TUF keys before
	// the API server validates the original v1alpha1 spec.
	if req.RequestKind != nil && req.RequestKind.Version != GroupVersion.Version {
		return
	}
	creating := req.Operation == admissionv1.Create
	if s.Metadata == nil {
		if !creating {
			return
		}
		s.Metadata = &TufMetadataConfig{}
	}
	if !creating && !s.Metadata.RoleAutoRefresh {
		return
	}
	secretName := defaultTufKeySecret
	if s.RootKeySecretRef != nil {
		secretName = s.RootKeySecretRef.Name
	}
	const week = 7 * 24 * time.Hour
	for _, entry := range []struct {
		config   **TufRoleConfig
		key      string
		interval time.Duration
	}{
		{&s.Metadata.Root, "root.pem", 39 * week},
		{&s.Metadata.Targets, "targets.pem", 48 * week},
		{&s.Metadata.Snapshot, "snapshot.pem", 48 * week},
		{&s.Metadata.Timestamp, "timestamp.pem", 48 * week},
	} {
		if *entry.config == nil {
			*entry.config = &TufRoleConfig{}
		}
		role := *entry.config
		if creating && role.Signer == nil {
			role.Signer = &TufSigner{KeyRef: &SecretKeySelector{
				LocalObjectReference: LocalObjectReference{Name: secretName},
				Key:                  entry.key,
			}}
		}
		if s.Metadata.RoleAutoRefresh {
			const defaultPolicy = 52 * week
			setDefault(&role.ExpirationPolicy, &metav1.Duration{Duration: defaultPolicy})
			if role.ExpirationPolicy.Duration != defaultPolicy {
				entry.interval = role.ExpirationPolicy.Duration / 2
			}
			setDefault(&role.RefreshInterval, &metav1.Duration{Duration: entry.interval})
		}
	}
}
