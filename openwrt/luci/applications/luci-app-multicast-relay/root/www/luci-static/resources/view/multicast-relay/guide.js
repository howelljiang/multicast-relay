'use strict';
'require view';
'require rpc';
'require ui';

var callStats = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'stats',
	expect: { '': {} }
});

var callGuide = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'guide',
	params: [ 'date' ],
	expect: { '': {} }
});

function pad2(value) {
	return String(value).padStart(2, '0');
}

function formatDate(date) {
	return '%04d-%s-%s'.format(date.getFullYear(), pad2(date.getMonth() + 1), pad2(date.getDate()));
}

function parseDate(value) {
	var parts = (value || '').split('-');
	if (parts.length != 3)
		return new Date();
	return new Date(Number(parts[0]), Number(parts[1]) - 1, Number(parts[2]));
}

function addDays(value, days) {
	var date = parseDate(value);
	date.setDate(date.getDate() + days);
	return formatDate(date);
}

function selectedDate() {
	var params = new URLSearchParams(window.location.search);
	return params.get('date') || formatDate(new Date());
}

function navigate(date) {
	var url = new URL(window.location.href);
	url.searchParams.set('date', date);
	window.location.href = url.toString();
}

function formatTime(value) {
	if (!value)
		return '--:--';
	return String(value).slice(0, 5);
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
		'style': 'max-width: 86px; max-height: 56px; object-fit: contain; margin-bottom: 6px;'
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

function showChannelSchedule(ch, centerDate) {
	var dates = [];
	for (var offset = -3; offset <= 3; offset++)
		dates.push(addDays(centerDate, offset));

	return Promise.all(dates.map(function(date) {
		return callGuide(date).then(function(guide) {
			return { date: date, guide: guide || {} };
		});
	})).then(function(results) {
		var rows = [ E('tr', [
			E('th', [ _('Date') ]),
			E('th', [ _('Time') ]),
			E('th', [ _('Program') ])
		]) ];
		var count = 0;

		results.forEach(function(result) {
			(result.guide.channels || []).forEach(function(channel) {
				if ((ch.id && channel.id != ch.id) || (!ch.id && channel.url != ch.url))
					return;
				(channel.programs || []).forEach(function(program) {
					count++;
					rows.push(E('tr', [
						E('td', [ result.date ]),
						E('td', [ '%s - %s'.format(formatTime(program.start), formatTime(program.stop)) ]),
						E('td', [ program.title || '-' ])
					]));
				});
			});
		});

		var content = count ? E('div', { 'style': 'max-height: 70vh; overflow: auto;' }, [
			E('table', { 'class': 'table' }, rows)
		]) : E('p', [ E('em', [ _('No guide data available.') ]) ]);

		ui.showModal(_('Program list - %s').format(ch.name || ch.id || '-'), [
			E('p', [ _('Showing programs from %s to %s.').format(dates[0], dates[dates.length - 1]) ]),
			content,
			E('div', { 'class': 'right' }, [
				E('button', { 'class': 'btn', 'click': ui.hideModal }, [ _('Close') ])
			])
		]);
	}).catch(function(err) {
		ui.addNotification(null, E('p', [ err.message || err ]), 'error');
	});
}

function renderName(ch, stats, date) {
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
	var nameButton = E('button', {
		'class': 'btn cbi-button cbi-button-neutral',
		'style': 'padding: 2px 6px; font-weight: 600;',
		'click': function() { return showChannelSchedule(ch, date); }
	}, [ ch.name || ch.id || '-' ]);
	return E('div', { 'style': 'display: flex; align-items: center; justify-content: center; gap: 6px; flex-wrap: wrap;' }, [
		nameButton,
		copyButton,
		playButton
	]);
}

function programHour(program) {
	var parts = String(program.start || '').split(':');
	if (parts.length < 2)
		return -1;
	var hour = Number(parts[0]);
	return isNaN(hour) ? -1 : hour;
}

function renderProgram(program) {
	return E('div', {
		'style': 'margin-bottom: 6px; padding: 4px; border-left: 3px solid #37c; background: rgba(51, 119, 204, 0.08);',
		'title': program.desc || ''
	}, [
		E('strong', [ program.title || '-' ]),
		E('br'),
		E('small', [ '%s - %s'.format(formatTime(program.start), formatTime(program.stop)) ])
	]);
}

function renderNavigation(date) {
	var input = E('input', {
		'type': 'date',
		'value': date,
		'change': function(ev) {
			if (ev.target.value)
				navigate(ev.target.value);
		}
	});

	return E('div', { 'class': 'cbi-section' }, [
		E('button', {
			'class': 'btn cbi-button',
			'click': function() { navigate(addDays(date, -1)); }
		}, [ _('Previous day') ]),
		' ',
		E('button', {
			'class': 'btn cbi-button cbi-button-apply',
			'click': function() { navigate(formatDate(new Date())); }
		}, [ _('Today') ]),
		' ',
		E('button', {
			'class': 'btn cbi-button',
			'click': function() { navigate(addDays(date, 1)); }
		}, [ _('Next day') ]),
		' ',
		input
	]);
}

function renderGuide(guide, stats, date) {
	var channels = guide.channels || [];
	if (!channels.length)
		return E('p', [ E('em', [ _('No guide data available.') ]) ]);

	var header = [ E('th', { 'style': 'min-width: 160px;' }, [ _('Channel') ]) ];
	for (var h = 0; h < 24; h++)
		header.push(E('th', { 'style': 'min-width: 160px;' }, [ '%s:00'.format(pad2(h)) ]));

	var rows = [ E('tr', header) ];
	channels.forEach(function(ch) {
		var buckets = [];
		for (var i = 0; i < 24; i++)
			buckets.push([]);

		(ch.programs || []).forEach(function(program) {
			var hour = programHour(program);
			if (hour >= 0 && hour < 24)
				buckets[hour].push(program);
		});

		var channelCell = E('div', { 'style': 'display: flex; flex-direction: column; align-items: center; gap: 4px; min-width: 240px; text-align: center;' }, [
			renderIcon(ch.logo, stats),
			renderName(ch, stats, date)
		]);
		var cells = [ E('td', { 'style': 'position: sticky; left: 0; background: inherit; z-index: 1; min-width: 260px; vertical-align: top;' }, [ channelCell ]) ];
		for (var h = 0; h < 24; h++) {
			cells.push(E('td', { 'style': 'vertical-align: top; min-width: 160px;' },
				buckets[h].length ? buckets[h].map(renderProgram) : [ E('span', { 'class': 'hide-open' }, [ '-' ]) ]));
		}
		rows.push(E('tr', cells));
	});

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ _('Program Guide') ]),
		E('div', { 'style': 'overflow-x: auto;' }, [
			E('table', { 'class': 'table' }, rows)
		])
	]);
}

return view.extend({
	load: function() {
		return Promise.all([ callGuide(selectedDate()), callStats() ]);
	},

	render: function(data) {
		var guide = data[0] || {};
		var stats = data[1] || {};
		var date = guide.date || selectedDate();
		return E('div', {}, [
			E('h2', [ _('IPTV Multicast Relay - Program Guide') ]),
			renderNavigation(date),
			renderGuide(guide, stats, date)
		]);
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
