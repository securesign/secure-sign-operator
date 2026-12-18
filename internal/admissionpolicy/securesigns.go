package admissionpolicy

import (
	rhtasv1 "github.com/securesign/operator/api/v1"
	arv1ac "k8s.io/client-go/applyconfigurations/admissionregistration/v1"
)

// A Securesign embeds the specs of its components, so it carries the references of
// Rekor (spec.rekor), Fulcio (spec.fulcio), Tuf (spec.tuf) and CTlog (spec.ctlog).
var securesigns = newPolicy(&rhtasv1.Securesign{},
	[]*arv1ac.VariableApplyConfiguration{
		varNamespace,
		varRHTAS,
		arv1ac.Variable().WithName("rekorTrillianNamespaces").WithExpression(`[?object.?spec.?rekor.?trillian.?ref.?namespace].filter(n, n != variables.ns)`),
		arv1ac.Variable().WithName("rekorTufNamespaces").WithExpression(`[?object.?spec.?rekor.?monitoring.?tuf.?ref.?namespace].filter(n, n != variables.ns)`),
		arv1ac.Variable().WithName("fulcioCtlogNamespaces").WithExpression(`[?object.?spec.?fulcio.?ctlog.?ref.?namespace].filter(n, n != variables.ns)`),
		arv1ac.Variable().WithName("ctlogTrillianNamespaces").WithExpression(`[?object.?spec.?ctlog.?trillian.?ref.?namespace].filter(n, n != variables.ns)`),
		arv1ac.Variable().WithName("ctlogFulcioNamespaces").WithExpression(`[?object.?spec.?ctlog.?fulcio.?ref.?namespace].filter(n, n != variables.ns)`),
		arv1ac.Variable().WithName("ctlogTufNamespaces").WithExpression(`[?object.?spec.?ctlog.?monitoring.?tuf.?ref.?namespace].filter(n, n != variables.ns)`),
		arv1ac.Variable().WithName("tufFulcioNamespaces").WithExpression(`object.?spec.?tuf.?fulcio.orValue([]).filter(b, has(b.ref)).map(b, b.ref.namespace).filter(n, n != variables.ns)`),
		arv1ac.Variable().WithName("tufRekorNamespaces").WithExpression(`object.?spec.?tuf.?rekor.orValue([]).filter(b, has(b.ref)).map(b, b.ref.namespace).filter(n, n != variables.ns)`),
		arv1ac.Variable().WithName("tufCtlogNamespaces").WithExpression(`object.?spec.?tuf.?ctlog.orValue([]).filter(b, has(b.ref)).map(b, b.ref.namespace).filter(n, n != variables.ns)`),
		arv1ac.Variable().WithName("tufTsaNamespaces").WithExpression(`object.?spec.?tuf.?tsa.orValue([]).filter(b, has(b.ref)).map(b, b.ref.namespace).filter(n, n != variables.ns)`),
	},
	[]*arv1ac.ValidationApplyConfiguration{
		// The operator creates trees in the referenced Trillian, hence update.
		arv1ac.Validation().
			WithExpression(`variables.rekorTrillianNamespaces.all(n, variables.rhtas.resource('trillians').namespace(n).check('update').allowed())`).
			WithMessageExpression(`'user ' + request.userInfo.username + ' is not allowed to update trillians in the namespace referenced by spec.rekor.trillian.ref'`).
			WithReason(reasonForbidden),
		arv1ac.Validation().
			WithExpression(`variables.rekorTufNamespaces.all(n, variables.rhtas.resource('tufs').namespace(n).check('get').allowed())`).
			WithMessageExpression(`'user ' + request.userInfo.username + ' is not allowed to get tufs in the namespace referenced by spec.rekor.monitoring.tuf.ref'`).
			WithReason(reasonForbidden),
		arv1ac.Validation().
			WithExpression(`variables.fulcioCtlogNamespaces.all(n, variables.rhtas.resource('ctlogs').namespace(n).check('get').allowed())`).
			WithMessageExpression(`'user ' + request.userInfo.username + ' is not allowed to get ctlogs in the namespace referenced by spec.fulcio.ctlog.ref'`).
			WithReason(reasonForbidden),
		// The operator creates trees in the referenced Trillian, hence update.
		arv1ac.Validation().
			WithExpression(`variables.ctlogTrillianNamespaces.all(n, variables.rhtas.resource('trillians').namespace(n).check('update').allowed())`).
			WithMessageExpression(`'user ' + request.userInfo.username + ' is not allowed to update trillians in the namespace referenced by spec.ctlog.trillian.ref'`).
			WithReason(reasonForbidden),
		arv1ac.Validation().
			WithExpression(`variables.ctlogFulcioNamespaces.all(n, variables.rhtas.resource('fulcios').namespace(n).check('get').allowed())`).
			WithMessageExpression(`'user ' + request.userInfo.username + ' is not allowed to get fulcios in the namespace referenced by spec.ctlog.fulcio.ref'`).
			WithReason(reasonForbidden),
		arv1ac.Validation().
			WithExpression(`variables.ctlogTufNamespaces.all(n, variables.rhtas.resource('tufs').namespace(n).check('get').allowed())`).
			WithMessageExpression(`'user ' + request.userInfo.username + ' is not allowed to get tufs in the namespace referenced by spec.ctlog.monitoring.tuf.ref'`).
			WithReason(reasonForbidden),
		arv1ac.Validation().
			WithExpression(`variables.tufFulcioNamespaces.all(n, variables.rhtas.resource('fulcios').namespace(n).check('get').allowed())`).
			WithMessageExpression(`'user ' + request.userInfo.username + ' is not allowed to get fulcios in the namespace referenced by spec.tuf.fulcio[*].ref'`).
			WithReason(reasonForbidden),
		arv1ac.Validation().
			WithExpression(`variables.tufRekorNamespaces.all(n, variables.rhtas.resource('rekors').namespace(n).check('get').allowed())`).
			WithMessageExpression(`'user ' + request.userInfo.username + ' is not allowed to get rekors in the namespace referenced by spec.tuf.rekor[*].ref'`).
			WithReason(reasonForbidden),
		arv1ac.Validation().
			WithExpression(`variables.tufCtlogNamespaces.all(n, variables.rhtas.resource('ctlogs').namespace(n).check('get').allowed())`).
			WithMessageExpression(`'user ' + request.userInfo.username + ' is not allowed to get ctlogs in the namespace referenced by spec.tuf.ctlog[*].ref'`).
			WithReason(reasonForbidden),
		arv1ac.Validation().
			WithExpression(`variables.tufTsaNamespaces.all(n, variables.rhtas.resource('timestampauthorities').namespace(n).check('get').allowed())`).
			WithMessageExpression(`'user ' + request.userInfo.username + ' is not allowed to get timestampauthorities in the namespace referenced by spec.tuf.tsa[*].ref'`).
			WithReason(reasonForbidden),
	},
)
