// Package admissionpolicy manages the ValidatingAdmissionPolicies that authorize
// cross-namespace references in RHTAS custom resources against the requesting user.
//
// Each guarded CRD has its own policy, written out in full in <resource>.go.
// A reference to another namespace is allowed only if the requesting user holds the
// listed verb on the referenced kind in that namespace. References to the object's
// own namespace are not checked. The whole namespace is checked, not the named CR,
// because component Services have fixed names per namespace and the operator contacts
// them regardless of the referenced name.
//
// An authorizer check costs 350000 of the 1000000 budget of one CEL expression, so an
// expression can check at most two references to other namespaces. Only references to
// other namespaces are checked; an expression that exceeds the budget denies the request.
package admissionpolicy

import (
	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/constants"
	"github.com/securesign/operator/internal/labels"
	arv1 "k8s.io/api/admissionregistration/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	arv1ac "k8s.io/client-go/applyconfigurations/admissionregistration/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
)

var (
	// varNamespace is the namespace of the admitted object.
	varNamespace = arv1ac.Variable().WithName("ns").WithExpression(`object.metadata.namespace`)
	// varRHTAS is the authorizer for the RHTAS API group; it checks the requesting user.
	varRHTAS = arv1ac.Variable().WithName("rhtas").WithExpression(`authorizer.group('rhtas.redhat.com')`)
)

const reasonForbidden = metav1.StatusReasonForbidden

var apiScheme = func() *runtime.Scheme {
	s := runtime.NewScheme()
	utilruntime.Must(rhtasv1.AddToScheme(s))
	return s
}()

// referencePolicy is the policy and binding that guard one CRD.
type referencePolicy struct {
	// resource is the plural name of the guarded resource.
	resource    string
	variables   []*arv1ac.VariableApplyConfiguration
	validations []*arv1ac.ValidationApplyConfiguration
}

// newPolicy guards the CRD of the given API type.
func newPolicy(guarded client.Object, variables []*arv1ac.VariableApplyConfiguration, validations []*arv1ac.ValidationApplyConfiguration) referencePolicy {
	gvk, err := apiutil.GVKForObject(guarded, apiScheme)
	if err != nil {
		panic(err)
	}
	resource, _ := meta.UnsafeGuessKindToResource(gvk)
	return referencePolicy{resource: resource.Resource, variables: variables, validations: validations}
}

// name is the name of both the policy and its binding.
func (p referencePolicy) name() string { return "rhtas-" + p.resource + "-validation" }

// crdName is the name of the CRD that owns the policy objects.
func (p referencePolicy) crdName() string { return p.resource + "." + rhtasv1.GroupVersion.Group }

func (p referencePolicy) policyConfig(owner *metav1ac.OwnerReferenceApplyConfiguration) *arv1ac.ValidatingAdmissionPolicyApplyConfiguration {
	return arv1ac.ValidatingAdmissionPolicy(p.name()).
		WithLabels(map[string]string{labels.LabelAppPartOf: constants.AppName}).
		WithOwnerReferences(owner).
		WithSpec(arv1ac.ValidatingAdmissionPolicySpec().
			WithFailurePolicy(arv1.Fail).
			WithMatchConstraints(arv1ac.MatchResources().
				WithResourceRules(arv1ac.NamedRuleWithOperations().
					WithAPIGroups(rhtasv1.GroupVersion.Group).
					WithAPIVersions(rhtasv1.GroupVersion.Version).
					WithOperations(arv1.Create, arv1.Update).
					WithResources(p.resource))).
			WithVariables(p.variables...).
			WithValidations(p.validations...))
}

func (p referencePolicy) bindingConfig(owner *metav1ac.OwnerReferenceApplyConfiguration) *arv1ac.ValidatingAdmissionPolicyBindingApplyConfiguration {
	return arv1ac.ValidatingAdmissionPolicyBinding(p.name()).
		WithLabels(map[string]string{labels.LabelAppPartOf: constants.AppName}).
		WithOwnerReferences(owner).
		WithSpec(arv1ac.ValidatingAdmissionPolicyBindingSpec().
			WithPolicyName(p.name()).
			WithValidationActions(arv1.Deny))
}

// policies lists the policy of every guarded CRD. Trillian and TimestampAuthority
// hold no references.
var policies = []referencePolicy{tufs, rekors, ctlogs, fulcios, consoles, securesigns}

// Names returns the names of the policies, which are also the names of their bindings.
func Names() []string {
	names := make([]string, 0, len(policies))
	for _, p := range policies {
		names = append(names, p.name())
	}
	return names
}
