package admissionpolicy

import (
	rhtasv1 "github.com/securesign/operator/api/v1"
	arv1ac "k8s.io/client-go/applyconfigurations/admissionregistration/v1"
)

var fulcios = newPolicy(&rhtasv1.Fulcio{},
	[]*arv1ac.VariableApplyConfiguration{
		varNamespace,
		varRHTAS,
		arv1ac.Variable().WithName("ctlogNamespaces").WithExpression(`[?object.?spec.?ctlog.?ref.?namespace].filter(n, n != variables.ns)`),
	},
	[]*arv1ac.ValidationApplyConfiguration{
		arv1ac.Validation().
			WithExpression(`variables.ctlogNamespaces.all(n, variables.rhtas.resource('ctlogs').namespace(n).check('get').allowed())`).
			WithMessageExpression(`'user ' + request.userInfo.username + ' is not allowed to get ctlogs in the namespace referenced by spec.ctlog.ref'`).
			WithReason(reasonForbidden),
	},
)
