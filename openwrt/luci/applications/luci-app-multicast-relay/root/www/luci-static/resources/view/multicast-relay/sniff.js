'use strict';
'require view';
'require rpc';
'require ui';

var callStatus = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'sniff_status',
	expect: { '': {} }
});

var callStart = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'sniff_start',
	expect: { '': {} }
});

var callStop = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'sniff_stop',
	expect: { '': {} }
});

var callCandidates = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'sniff_candidates',
	expect: { candidates: [] }
});

var callTemplates = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'sniff_templates',
	expect: { templates: [] }
});

var callGenerate = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'sniff_generate',
	params: [ 'providerName', 'preview' ],
	expect: { '': {} }
});

function fmtTime(value) {
	return value ? new Date(value).toLocaleString() : '-';
}

function confidence(value) {
	return '%d%%'.format(Math.round((value || 0) * 100));
}

function renderStatus(status) {
	var start = E('button', {
		'class': 'btn cbi-button cbi-button-apply',
		'click': ui.createHandlerFn(this, function() {
			return callStart().then(function() { window.location.reload(); });
		})
	}, [ _('Start') ]);

	var stop = E('button', {
		'class': 'btn cbi-button cbi-button-remove',
		'click': ui.createHandlerFn(this, function() {
			return callStop().then(function() { window.location.reload(); });
		})
	}, [ _('Stop') ]);

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ _('HTTP Sniffing') ]),
		E('table', { 'class': 'table' }, [
			E('tr', [ E('th', [ _('Enabled') ]), E('td', [ status.enabled ? _('Yes') : _('No') ]) ]),
			E('tr', [ E('th', [ _('Running') ]), E('td', [ status.running ? _('Yes') : _('No') ]) ]),
			E('tr', [ E('th', [ _('Interface') ]), E('td', [ status.interface || '-' ]) ]),
			E('tr', [ E('th', [ _('HTTP Records') ]), E('td', [ status.httpRecords || 0 ]) ]),
			E('tr', [ E('th', [ _('Candidates') ]), E('td', [ status.candidateCount || 0 ]) ]),
			E('tr', [ E('th', [ _('Last Candidate') ]), E('td', [ fmtTime(status.lastCandidateAt) ]) ]),
			E('tr', [ E('th', [ _('Last Error') ]), E('td', [ status.lastError || '-' ]) ])
		]),
		E('p', [ start, ' ', stop ])
	]);
}

function renderEvidence(items) {
	if (!items || !items.length)
		return '-';
	return E('ul', items.map(function(item) { return E('li', [ item ]); }));
}

function renderCandidateDetail(c) {
	return E('details', {}, [
		E('summary', [ _('Details') ]),
		E('h4', [ _('Evidence') ]),
		renderEvidence(c.classification && c.classification.evidence),
		E('h4', [ _('Request') ]),
		E('pre', { 'style': 'white-space: pre-wrap; max-height: 260px; overflow: auto;' }, [
			(c.request.method || '') + ' ' + (c.request.url || '') + '\n\n' + (c.request.bodySample || '')
		]),
		E('h4', [ _('Response Sample') ]),
		E('pre', { 'style': 'white-space: pre-wrap; max-height: 360px; overflow: auto;' }, [ c.response.bodySample || '-' ]),
		E('h4', [ _('Sensitive Fields') ]),
		E('p', [ (c.privacy && c.privacy.sensitiveFields && c.privacy.sensitiveFields.join(', ')) || '-' ])
	]);
}

function renderCandidates(candidates) {
	var rows = [ E('tr', [
		E('th', [ _('Type') ]),
		E('th', [ _('Confidence') ]),
		E('th', [ _('URL') ]),
		E('th', [ _('Last Seen') ]),
		E('th', [ _('Details') ])
	]) ];

	(candidates || []).forEach(function(c) {
		rows.push(E('tr', [
			E('td', [ (c.classification && c.classification.type) || 'unknown' ]),
			E('td', [ confidence(c.classification && c.classification.confidence) ]),
			E('td', { 'style': 'max-width: 420px; overflow-wrap: anywhere;' }, [ c.request.url || '-' ]),
			E('td', [ fmtTime(c.lastSeen) ]),
			E('td', [ renderCandidateDetail(c) ])
		]));
	});

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ _('Candidate Interfaces') ]),
		candidates && candidates.length ? E('table', { 'class': 'table' }, rows) : E('p', [ E('em', [ _('No candidates captured yet.') ]) ])
	]);
}

function renderTemplates(templates) {
	var rows = [ E('tr', [
		E('th', [ _('Name') ]),
		E('th', [ _('Updated') ]),
		E('th', [ _('Private Data') ]),
		E('th', [ _('Action') ])
	]) ];

	(templates || []).forEach(function(t) {
		var preview = E('button', {
			'class': 'btn cbi-button',
			'click': ui.createHandlerFn(this, function() {
				return callGenerate(t.name, true).then(function(result) {
					ui.showModal(_('Generated Script Preview'), [
						E('h4', [ _('Channels Script') ]),
						E('pre', [ result.channelsScript || '-' ]),
						E('h4', [ _('EPG Script') ]),
						E('pre', [ result.epgScript || '-' ]),
						E('div', { 'class': 'right' }, [ E('button', { 'class': 'btn', 'click': ui.hideModal }, [ _('Close') ]) ])
					]);
				});
			})
		}, [ _('Preview') ]);

		rows.push(E('tr', [
			E('td', [ t.name || '-' ]),
			E('td', [ fmtTime(t.updatedAt) ]),
			E('td', [ t.hasPrivate ? _('Yes') : _('No') ]),
			E('td', [ preview ])
		]));
	});

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ _('Saved Templates') ]),
		templates && templates.length ? E('table', { 'class': 'table' }, rows) : E('p', [ E('em', [ _('No templates saved yet.') ]) ])
	]);
}

return view.extend({
	load: function() {
		return Promise.all([
			callStatus(),
			callCandidates(),
			callTemplates()
		]);
	},

	render: function(data) {
		return E('div', {}, [
			E('h2', [ _('IPTV Multicast Relay - Sniff') ]),
			E('p', [ _('This page only analyzes cleartext HTTP captured on the configured IPTV interface. Sensitive fields are redacted until explicitly confirmed.') ]),
			renderStatus(data[0] || {}),
			renderCandidates(data[1] || []),
			renderTemplates(data[2] || [])
		]);
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
