package admissionpolicy

import (
	rhtasv1 "github.com/securesign/operator/api/v1"
	arv1ac "k8s.io/client-go/applyconfigurations/admissionregistration/v1"
)

var tufs = newPolicy(&rhtasv1.Tuf{},
	[]*arv1ac.VariableApplyConfiguration{
		varNamespace,
		varRHTAS,
		arv1ac.Variable().WithName("fulcioNamespaces").WithExpression(`object.?spec.?fulcio.orValue([]).filter(b, has(b.ref)).map(b, b.ref.namespace).filter(n, n != variables.ns)`),
		arv1ac.Variable().WithName("rekorNamespaces").WithExpression(`object.?spec.?rekor.orValue([]).filter(b, has(b.ref)).map(b, b.ref.namespace).filter(n, n != variables.ns)`),
		arv1ac.Variable().WithName("ctlogNamespaces").WithExpression(`object.?spec.?ctlog.orValue([]).filter(b, has(b.ref)).map(b, b.ref.namespace).filter(n, n != variables.ns)`),
		arv1ac.Variable().WithName("tsaNamespaces").WithExpression(`object.?spec.?tsa.orValue([]).filter(b, has(b.ref)).map(b, b.ref.namespace).filter(n, n != variables.ns)`),
	},
	[]*arv1ac.ValidationApplyConfiguration{
		arv1ac.Validation().
			WithExpression(`variables.fulcioNamespaces.all(n, variables.rhtas.resource('fulcios').namespace(n).check('get').allowed())`).
			WithMessageExpression(`'user ' + request.userInfo.username + ' is not allowed to get fulcios in the namespace referenced by spec.fulcio[*].ref'`).
			WithReason(reasonForbidden),
		arv1ac.Validation().
			WithExpression(`variables.rekorNamespaces.all(n, variables.rhtas.resource('rekors').namespace(n).check('get').allowed())`).
			WithMessageExpression(`'user ' + request.userInfo.username + ' is not allowed to get rekors in the namespace referenced by spec.rekor[*].ref'`).
			WithReason(reasonForbidden),
		arv1ac.Validation().
			WithExpression(`variables.ctlogNamespaces.all(n, variables.rhtas.resource('ctlogs').namespace(n).check('get').allowed())`).
			WithMessageExpression(`'user ' + request.userInfo.username + ' is not allowed to get ctlogs in the namespace referenced by spec.ctlog[*].ref'`).
			WithReason(reasonForbidden),
		arv1ac.Validation().
			WithExpression(`variables.tsaNamespaces.all(n, variables.rhtas.resource('timestampauthorities').namespace(n).check('get').allowed())`).
			WithMessageExpression(`'user ' + request.userInfo.username + ' is not allowed to get timestampauthorities in the namespace referenced by spec.tsa[*].ref'`).
			WithReason(reasonForbidden),
	},
)
