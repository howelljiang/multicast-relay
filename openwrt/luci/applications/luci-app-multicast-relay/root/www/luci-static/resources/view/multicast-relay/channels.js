'use strict';
'require view';
'require rpc';

var callChannels = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'channels',
	expect: { channels: [] }
});

function tableOrEmpty(rows, emptyText) {
	if (!rows || !rows.length)
		return E('p', [ E('em', [ emptyText ]) ]);
	return E('table', { 'class': 'table' }, rows);
}

function renderIcon(logo) {
	if (!logo)
		return '-';
	return E('img', {
		'src': logo,
		'style': 'max-width: 48px; max-height: 32px; object-fit: contain;'
	});
}

function renderChannels(channels) {
	var rows = [ E('tr', [
		E('th', [ _('Category') ]),
		E('th', [ _('Channel ID') ]),
		E('th', [ _('Icon') ]),
		E('th', [ _('Name') ]),
		E('th', [ _('Address') ])
	]) ];

	(channels || []).forEach(function(ch) {
		rows.push(E('tr', [
			E('td', [ ch.category || '-' ]),
			E('td', [ ch.id || '-' ]),
			E('td', [ renderIcon(ch.logo) ]),
			E('td', [ ch.name || '-' ]),
			E('td', [ E('code', [ ch.url || '-' ]) ])
		]));
	});

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ _('Channels') ]),
		E('p', [ _('Total channels: %d').format((channels || []).length) ]),
		tableOrEmpty(channels && channels.length ? rows : [], _('No channels configured.'))
	]);
}

return view.extend({
	load: function() {
		return callChannels();
	},

	render: function(channels) {
		return E('div', {}, [
			E('h2', [ _('IPTV Multicast Relay - Channels') ]),
			renderChannels(channels || [])
		]);
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
