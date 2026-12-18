package admissionpolicy

import (
	rhtasv1 "github.com/securesign/operator/api/v1"
	arv1ac "k8s.io/client-go/applyconfigurations/admissionregistration/v1"
)

//nolint:goconst // each policy is written out in full so that it reads on its own
var ctlogs = newPolicy(&rhtasv1.CTlog{},
	[]*arv1ac.VariableApplyConfiguration{
		varNamespace,
		varRHTAS,
		arv1ac.Variable().WithName("trillianNamespaces").WithExpression(`[?object.?spec.?trillian.?ref.?namespace].filter(n, n != variables.ns)`),
		arv1ac.Variable().WithName("fulcioNamespaces").WithExpression(`[?object.?spec.?fulcio.?ref.?namespace].filter(n, n != variables.ns)`),
		arv1ac.Variable().WithName("tufNamespaces").WithExpression(`[?object.?spec.?monitoring.?tuf.?ref.?namespace].filter(n, n != variables.ns)`),
	},
	[]*arv1ac.ValidationApplyConfiguration{
		// The operator creates trees in the referenced Trillian, hence update.
		arv1ac.Validation().
			WithExpression(`variables.trillianNamespaces.all(n, variables.rhtas.resource('trillians').namespace(n).check('update').allowed())`).
			WithMessageExpression(`'user ' + request.userInfo.username + ' is not allowed to update trillians in the namespace referenced by spec.trillian.ref'`).
			WithReason(reasonForbidden),
		arv1ac.Validation().
			WithExpression(`variables.fulcioNamespaces.all(n, variables.rhtas.resource('fulcios').namespace(n).check('get').allowed())`).
			WithMessageExpression(`'user ' + request.userInfo.username + ' is not allowed to get fulcios in the namespace referenced by spec.fulcio.ref'`).
			WithReason(reasonForbidden),
		arv1ac.Validation().
			WithExpression(`variables.tufNamespaces.all(n, variables.rhtas.resource('tufs').namespace(n).check('get').allowed())`).
			WithMessageExpression(`'user ' + request.userInfo.username + ' is not allowed to get tufs in the namespace referenced by spec.monitoring.tuf.ref'`).
			WithReason(reasonForbidden),
	},
)
