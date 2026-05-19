'use strict';
'require view';
'require rpc';
'require ui';

var callStats = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'stats',
	expect: { '': {} }
});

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

function iconURL(logo, stats) {
	if (!logo || logo.charAt(0) != '/')
		return logo;
	return relayBase(stats) + logo;
}

function renderIcon(logo, stats) {
	logo = iconURL(logo, stats);
	if (!logo)
		return null;
	return E('img', {
		'src': logo,
		'style': 'max-width: 72px; max-height: 48px; object-fit: contain; flex: 0 0 auto;'
	});
}

function relayBase(stats) {
	var listen = (stats && stats.listenAddr) || '0.0.0.0:8088';
	var port = '8088';
	var idx = listen.lastIndexOf(':');
	if (idx >= 0 && listen.slice(idx + 1))
		port = listen.slice(idx + 1);
	return 'http://%s:%s'.format(window.location.hostname, port);
}

function relayURL(ch, stats) {
	if (ch.id)
		return '%s/channel/%s'.format(relayBase(stats), encodeURIComponent(ch.id));
	try {
		var u = new URL(ch.url || '');
		var proto = u.protocol.replace(':', '');
		if (proto != 'udp' && proto != 'rtp')
			return '';
		return '%s/%s/%s'.format(relayBase(stats), proto, u.host);
	} catch (e) {
		return '';
	}
}

function playerURL(ch) {
	if (!ch.id)
		return '';
	return L.url('admin/services/multicast_relay/player') + '?channel=' + encodeURIComponent(ch.id);
}

function playURL(ch, stats) {
	return window.location.protocol == 'https:' ? relayURL(ch, stats) : playerURL(ch) || relayURL(ch, stats);
}

function writeClipboard(text) {
	if (navigator.clipboard && navigator.clipboard.writeText)
		return navigator.clipboard.writeText(text);

	var ta = document.createElement('textarea');
	ta.value = text;
	ta.style.position = 'fixed';
	ta.style.opacity = '0';
	document.body.appendChild(ta);
	ta.focus();
	ta.select();
	var ok = document.execCommand('copy');
	document.body.removeChild(ta);
	return ok ? Promise.resolve() : Promise.reject(new Error(_('Copy failed')));
}

function copyRelayURL(ch, stats) {
	var url = relayURL(ch, stats);
	if (!url) {
		ui.addNotification(null, E('p', [ _('No relay URL available for this channel.') ]), 'error');
		return;
	}
	return writeClipboard(url).then(function() {
		ui.addNotification(null, E('p', [ _('Relay URL copied: %s').format(url) ]), 'info');
	}).catch(function(err) {
		ui.addNotification(null, E('p', [ err.message || err ]), 'error');
	});
}

function playRelayURL(ch, stats) {
	var url = playURL(ch, stats);
	if (!url) {
		ui.addNotification(null, E('p', [ _('No playable URL available for this channel.') ]), 'error');
		return;
	}
	window.open(url, 'multicast_relay_player', 'noopener');
}

function renderName(ch, stats) {
	var copyButton = E('button', {
		'class': 'btn cbi-button cbi-button-neutral',
		'style': 'padding: 2px 6px;',
		'disabled': relayURL(ch, stats) ? null : 'disabled',
		'click': function() { return copyRelayURL(ch, stats); }
	}, [ _('Copy URL') ]);
	var playButton = E('button', {
		'class': 'btn cbi-button cbi-button-apply',
		'style': 'padding: 2px 6px;',
		'disabled': playURL(ch, stats) ? null : 'disabled',
		'click': function() { return playRelayURL(ch, stats); }
	}, [ _('Play Now') ]);
	return E('div', { 'style': 'display: flex; align-items: center; gap: 10px; min-width: 260px;' }, [
			renderIcon(ch.logo, stats),
		E('span', { 'style': 'font-weight: 600;' }, [ ch.name || '-' ]),
		copyButton,
		playButton
	]);
}

function renderChannels(channels, stats) {
	var rows = [ E('tr', [
		E('th', [ _('Category') ]),
		E('th', [ _('Channel ID') ]),
		E('th', [ _('Name') ]),
		E('th', [ _('Address') ])
	]) ];

	(channels || []).forEach(function(ch) {
		rows.push(E('tr', [
			E('td', [ ch.category || '-' ]),
			E('td', [ ch.id || '-' ]),
			E('td', [ renderName(ch, stats) ]),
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
		return Promise.all([ callChannels(), callStats() ]);
	},

	render: function(data) {
		var channels = data[0] || [];
		var stats = data[1] || {};
		return E('div', {}, [
			E('h2', [ _('IPTV Multicast Relay - Channels') ]),
			renderChannels(channels, stats)
		]);
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
