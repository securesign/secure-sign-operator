package v1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// ServiceReferenceGrant authorizes references from selected namespaces to
// named component resources in the grant's namespace.
// +kubebuilder:object:root=true
type ServiceReferenceGrant struct {
	metav1.TypeMeta `json:",inline"`
	// +optional
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +required
	Spec ServiceReferenceGrantSpec `json:"spec"`
}

// ServiceReferenceGrantSpec is immutable; delete and recreate a grant to
// change its authorization.
// +kubebuilder:validation:XValidation:rule="oldSelf == null || self == oldSelf",message="spec is immutable; delete and recreate the grant to change authorization"
type ServiceReferenceGrantSpec struct {
	// FromNamespaces lists namespaces allowed to reference the named targets.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=63
	// +kubebuilder:validation:items:Pattern="^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"
	// +listType=set
	// +required
	FromNamespaces []string `json:"fromNamespaces"`

	// To lists exact component resources in this grant's namespace.
	// +kubebuilder:validation:MinItems=1
	// +listType=map
	// +listMapKey=kind
	// +listMapKey=name
	// +required
	To []ServiceReferenceGrantTarget `json:"to"`
}

// ServiceReferenceGrantTarget identifies a component resource allowed as a
// cross-namespace reference target.
type ServiceReferenceGrantTarget struct {
	// Kind is the RHTAS component kind.
	// +kubebuilder:validation:Enum=Console;CTlog;Fulcio;Rekor;TimestampAuthority;Trillian;Tuf
	// +required
	Kind string `json:"kind"`

	// Name is the exact name of the target resource.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +required
	Name string `json:"name"`
}

// +kubebuilder:object:root=true
type ServiceReferenceGrantList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	// +required
	Items []ServiceReferenceGrant `json:"items"`
}
