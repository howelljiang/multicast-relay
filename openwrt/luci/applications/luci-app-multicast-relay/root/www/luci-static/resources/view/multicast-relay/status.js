'use strict';
'require view';
'require rpc';
'require ui';

var UI_VERSION = '2026-05-20-frontend-1';

var callStats = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'stats',
	expect: { '': {} }
});

var callStreams = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'streams',
	expect: { streams: [] }
});

var callClients = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'clients',
	expect: { clients: [] }
});

var callRefreshStatus = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'refresh_status',
	expect: { '': {} }
});

var callRefresh = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'refresh',
	expect: { '': {} }
});

var callKickClient = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'kick_client',
	params: [ 'id' ],
	expect: { '': {} }
});

function formatMB(bytes) {
	return ((bytes || 0) / 1048576).toFixed(1) + ' MB';
}

function formatDuration(startTime) {
	var start = new Date(startTime).getTime();
	if (!start)
		return '-';

	var seconds = Math.max(0, Math.floor((Date.now() - start) / 1000));
	var h = Math.floor(seconds / 3600);
	var m = Math.floor((seconds % 3600) / 60);
	var s = seconds % 60;

	if (h > 0)
		return '%dh %dm %ds'.format(h, m, s);
	if (m > 0)
		return '%dm %ds'.format(m, s);
	return '%ds'.format(s);
}

function relayBase(stats) {
	var listen = (stats && stats.listenAddr) || '0.0.0.0:8088';
	var port = '8088';
	var idx = listen.lastIndexOf(':');
	if (idx >= 0 && listen.slice(idx + 1))
		port = listen.slice(idx + 1);
	return 'http://%s:%s'.format(window.location.hostname, port);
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

function copyURL(url) {
	return writeClipboard(url).then(function() {
		ui.addNotification(null, E('p', [ _('URL copied: %s').format(url) ]), 'info');
	}).catch(function(err) {
		ui.addNotification(null, E('p', [ err.message || err ]), 'error');
	});
}

function tableOrEmpty(rows, emptyText) {
	if (!rows || !rows.length)
		return E('p', [ E('em', [ emptyText ]) ]);
	return E('table', { 'class': 'table' }, rows);
}

function renderSummary(stats) {
	var rows = [
		E('tr', [ E('th', [ _('Service') ]), E('td', [ stats.serviceRunning ? _('Running') : _('Stopped') ]) ]),
		E('tr', [ E('th', [ _('Listen Address') ]), E('td', [ stats.listenAddr || '-' ]) ]),
		E('tr', [ E('th', [ _('Multicast Interface') ]), E('td', [ stats.multicastInterface || _('<system default>') ]) ]),
		E('tr', [ E('th', [ _('Raw HTTP Clients') ]), E('td', [ '%s / %s'.format(stats.rawHTTPClients || 0, stats.maxClients || 0) ]) ]),
		E('tr', [ E('th', [ _('Shared Streams') ]), E('td', [ stats.activeStreams || 0 ]) ])
	];
	if (stats.error)
		rows.push(E('tr', [ E('th', [ _('Error') ]), E('td', [ stats.error ]) ]));

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ _('Service Status') ]),
		E('table', { 'class': 'table' }, rows)
	]);
}

function renderServiceURLs(stats) {
	var base = relayBase(stats);
	var paths = [ 'playlist.m3u', 'playlist-hls.m3u', 'playlist-hls-compat.m3u', 'playlist-hls-fmp4.m3u', 'epg.xml' ];
	var rows = [ E('tr', [ E('th', [ _('Service') ]), E('th', [ _('URL') ]), E('th', [ _('Action') ]) ]) ];

	paths.forEach(function(path) {
		var url = '%s/%s'.format(base, path);
		var button = E('button', {
			'class': 'btn cbi-button cbi-button-neutral',
			'click': function() { return copyURL(url); }
		}, [ _('Copy') ]);
		rows.push(E('tr', [
			E('td', [ path ]),
			E('td', [ E('code', [ url ]) ]),
			E('td', [ button ])
		]));
	});

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ _('Service URLs') ]),
		E('table', { 'class': 'table' }, rows)
	]);
}

function renderRefreshStatus(status) {
	var button = E('button', {
		'class': 'btn cbi-button cbi-button-apply',
		'click': ui.createHandlerFn(this, function() {
			button.disabled = true;
			return callRefresh().then(function() {
				window.setTimeout(function() { window.location.reload(); }, 1000);
			}).catch(function(err) {
				button.disabled = false;
				ui.addNotification(null, E('p', [ err.message || err ]), 'error');
			});
		})
	}, [ _('Refresh now') ]);

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ _('Playlist/EPG Refresh') ]),
		E('table', { 'class': 'table' }, [
			E('tr', [ E('th', [ _('State') ]), E('td', [ status.running ? _('Running') : _('Idle') ]) ]),
			E('tr', [ E('th', [ _('Last Start') ]), E('td', [ status.lastStart ? new Date(status.lastStart).toLocaleString() : '-' ]) ]),
			E('tr', [ E('th', [ _('Last End') ]), E('td', [ status.lastEnd ? new Date(status.lastEnd).toLocaleString() : '-' ]) ]),
			E('tr', [ E('th', [ _('Last Result') ]), E('td', [ status.lastSuccess ? _('Success') : _('Not successful') ]) ]),
			E('tr', [ E('th', [ _('Channels') ]), E('td', [ status.channelCount || 0 ]) ]),
			E('tr', [ E('th', [ _('EPG') ]), E('td', [ '%s OK / %s Failed'.format(status.epgSuccess || 0, status.epgFailed || 0) ]) ]),
			E('tr', [ E('th', [ _('Error') ]), E('td', [ status.lastError || '-' ]) ])
		]),
		E('p', [ button ])
	]);
}

function renderClients(clients) {
	var rows = [ E('tr', [
		E('th', [ _('Channel') ]),
		E('th', [ _('Stream') ]),
		E('th', [ _('Client IP') ]),
		E('th', [ _('Endpoint') ]),
		E('th', [ _('Duration') ]),
		E('th', [ _('Sent') ]),
		E('th', [ _('User-Agent') ]),
		E('th', [ _('Action') ])
	]) ];

	(clients || []).forEach(function(c) {
		var button = E('button', {
			'class': 'btn cbi-button cbi-button-remove',
			'click': ui.createHandlerFn(this, function() {
				button.disabled = true;
				return callKickClient(c.id).then(function() {
					window.setTimeout(function() { window.location.reload(); }, 500);
				}).catch(function(err) {
					button.disabled = false;
					ui.addNotification(null, E('p', [ err.message || err ]), 'error');
				});
			})
		}, [ _('Kick') ]);

		rows.push(E('tr', [
			E('td', [ c.channelName || '-' ]),
			E('td', [ E('code', [ c.stream || c.addr || '-' ]) ]),
			E('td', [ c.remoteAddr || '-' ]),
			E('td', [ c.endpoint || '-' ]),
			E('td', [ formatDuration(c.startTime) ]),
			E('td', [ formatMB(c.bytesSent) ]),
			E('td', { 'style': 'max-width: 320px; overflow-wrap: anywhere;' }, [ c.userAgent || '-' ]),
			E('td', [ button ])
		]));
	});

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ _('Raw HTTP Clients') ]),
		tableOrEmpty(clients && clients.length ? rows : [], _('No raw HTTP clients.'))
	]);
}

function renderStreams(streams) {
	var rows = [ E('tr', [
		E('th', [ _('Stream') ]),
		E('th', [ _('Address') ]),
		E('th', [ _('Clients') ]),
		E('th', [ _('Bytes Read') ])
	]) ];

	(streams || []).forEach(function(s) {
		rows.push(E('tr', [
			E('td', [ s.key || s.Key || '-' ]),
			E('td', [ s.addr || s.Addr || '-' ]),
			E('td', [ s.subscriberCount || s.SubscriberCount || 0 ]),
			E('td', [ formatMB(s.bytesRead || s.BytesRead || 0) ])
		]));
	});

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ _('Shared Streams') ]),
		tableOrEmpty(streams && streams.length ? rows : [], _('No shared WebSocket/HLS streams.'))
	]);
}

return view.extend({
	load: function() {
		return Promise.all([
			callStats(),
			callClients(),
			callStreams(),
			callRefreshStatus()
		]);
	},

	render: function(data) {
		return E('div', {}, [
			E('h2', [ _('IPTV Multicast Relay - Status') ]),
			E('p', { 'style': 'color: #666; font-size: 12px;' }, [ _('LuCI UI version: %s').format(UI_VERSION) ]),
			renderSummary(data[0] || {}),
			renderServiceURLs(data[0] || {}),
			renderRefreshStatus(data[3] || {}),
			renderClients(data[1] || []),
			renderStreams(data[2] || [])
		]);
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
