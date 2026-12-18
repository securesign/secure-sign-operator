package admissionpolicy

import (
	rhtasv1 "github.com/securesign/operator/api/v1"
	arv1ac "k8s.io/client-go/applyconfigurations/admissionregistration/v1"
)

//nolint:goconst // each policy is written out in full so that it reads on its own
var consoles = newPolicy(&rhtasv1.Console{},
	[]*arv1ac.VariableApplyConfiguration{
		varNamespace,
		varRHTAS,
		arv1ac.Variable().WithName("rekorNamespaces").WithExpression(`[?object.?spec.?ui.?rekor.?ref.?namespace].filter(n, n != variables.ns)`),
		arv1ac.Variable().WithName("tufNamespaces").WithExpression(`[?object.?spec.?api.?tuf.?ref.?namespace].filter(n, n != variables.ns)`),
	},
	[]*arv1ac.ValidationApplyConfiguration{
		arv1ac.Validation().
			WithExpression(`variables.rekorNamespaces.all(n, variables.rhtas.resource('rekors').namespace(n).check('get').allowed())`).
			WithMessageExpression(`'user ' + request.userInfo.username + ' is not allowed to get rekors in the namespace referenced by spec.ui.rekor.ref'`).
			WithReason(reasonForbidden),
		arv1ac.Validation().
			WithExpression(`variables.tufNamespaces.all(n, variables.rhtas.resource('tufs').namespace(n).check('get').allowed())`).
			WithMessageExpression(`'user ' + request.userInfo.username + ' is not allowed to get tufs in the namespace referenced by spec.api.tuf.ref'`).
			WithReason(reasonForbidden),
	},
)
