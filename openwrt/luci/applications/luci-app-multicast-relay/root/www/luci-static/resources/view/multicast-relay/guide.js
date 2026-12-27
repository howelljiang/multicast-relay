'use strict';
'require view';
'require rpc';
'require ui';

var PAGE_SIZE = 20;

var callStats = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'stats',
	expect: { '': {} }
});

var callGuide = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'guide',
	params: [ 'date', 'channel', 'page', 'pageSize' ],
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

function selectedPage() {
	var params = new URLSearchParams(window.location.search);
	var p = Number(params.get('page') || 1);
	return isNaN(p) || p < 1 ? 1 : Math.floor(p);
}

function navigate(date, page) {
	var url = new URL(window.location.href);
	url.searchParams.set('date', date);
	url.searchParams.set('page', String(page || 1));
	window.location.href = url.toString();
}

function formatTime(value) {
	if (!value)
		return '--:--';
	return String(value).slice(0, 5);
}

function iconURL(logo, stats) {
	if (!logo)
		return logo;
	if (logo.indexOf('/icon/') === 0)
		return '/luci-static/multicast-relay-icons/' + encodeURIComponent(logo.slice(6)) + '.jpg';
	if (logo.charAt(0) != '/')
		return logo;
	return relayBase(stats) + logo;
}

function renderIcon(logo, stats) {
	logo = iconURL(logo, stats);
	if (!logo)
		return null;
	return E('img', {
		'src': logo,
		'loading': 'lazy',
		'decoding': 'async',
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
	return ok ? Promise.resolve() : Promise.reject(new Error('复制失败'));
}

function copyRelayURL(ch, stats) {
	var url = relayURL(ch, stats);
	if (!url) {
		ui.addNotification(null, E('p', [ '该频道暂无可用播放地址。' ]), 'error');
		return;
	}
	return writeClipboard(url).then(function() {
		ui.addNotification(null, E('p', [ '已复制播放地址：%s'.format(url) ]), 'info');
	}).catch(function(err) {
		ui.addNotification(null, E('p', [ err.message || err ]), 'error');
	});
}

function playRelayURL(ch, stats) {
	var url = relayURL(ch, stats);
	if (!url) {
		ui.addNotification(null, E('p', [ '该频道暂无可播放地址。' ]), 'error');
		return;
	}
	window.open(url, 'multicast_relay_player', 'noopener');
}

function replayHLSURL(ch, program, stats) {
	if (!ch || !ch.id || !program || !program.startCompact || !program.stopCompact)
		return '';
	return '%s/replay/%s/index.m3u8?start=%s&end=%s'.format(
		relayBase(stats),
		encodeURIComponent(ch.id),
		encodeURIComponent(program.startCompact),
		encodeURIComponent(program.stopCompact)
	);
}

function replayPlayerURL(ch, program, stats) {
	if (!ch || !ch.id || !program || !program.startCompact || !program.stopCompact)
		return '';
	var path = '/replay/%s/index.m3u8?start=%s&end=%s'.format(
		encodeURIComponent(ch.id),
		encodeURIComponent(program.startCompact),
		encodeURIComponent(program.stopCompact)
	);
	var title = (ch.name || ch.id) + ' - ' + (program.title || '');
	return '%s/?replay=%s&title=%s'.format(relayBase(stats), encodeURIComponent(path), encodeURIComponent(title));
}

function showChannelSchedule(ch, centerDate, stats) {
	var dates = [];
	for (var offset = -3; offset <= 3; offset++)
		dates.push(addDays(centerDate, offset));

	return Promise.all(dates.map(function(date) {
		return callGuide(date, ch.id || '', 0, 0).then(function(guide) {
			return { date: date, guide: guide || {} };
		});
	})).then(function(results) {
		var rows = [ E('tr', [
			E('th', [ '日期' ]),
			E('th', [ '时段' ]),
			E('th', [ '节目名称' ]),
			E('th', [ '操作' ])
		]) ];
		var count = 0;

		results.forEach(function(result) {
			(result.guide.channels || []).forEach(function(channel) {
				if ((ch.id && channel.id != ch.id) || (!ch.id && channel.url != ch.url))
					return;
				(channel.programs || []).forEach(function(program) {
					count++;
					var actions = '-';
					if (program.canReplay && ch.id && program.startCompact && program.stopCompact) {
						actions = E('div', { 'style': 'display: flex; gap: 4px;' }, [
							E('button', {
								'class': 'btn cbi-button cbi-button-apply',
								'style': 'padding: 1px 6px; font-size: 11px;',
								'click': function() { window.open(replayPlayerURL(ch, program, stats), 'multicast_relay_player', 'noopener'); }
							}, [ '回看' ]),
							E('button', {
								'class': 'btn cbi-button cbi-button-neutral',
								'style': 'padding: 1px 6px; font-size: 11px;',
								'click': function() {
									var u = replayHLSURL(ch, program, stats);
									writeClipboard(u).then(function() {
										ui.addNotification(null, E('p', [ '已复制回放地址：%s'.format(u) ]), 'info');
									});
								}
							}, [ '复制回放' ])
						]);
					}
					rows.push(E('tr', [
						E('td', [ result.date ]),
						E('td', [ '%s - %s'.format(formatTime(program.start), formatTime(program.stop)) ]),
						E('td', [ program.title || '-' ]),
						E('td', [ actions ])
					]));
				});
			});
		});

		var content = count ? E('div', { 'style': 'max-height: 70vh; overflow: auto;' }, [
			E('table', { 'class': 'table' }, rows)
		]) : E('p', [ E('em', [ '暂无节目单数据。' ]) ]);

		ui.showModal('节目单 - %s'.format(ch.name || ch.id || '-'), [
			E('p', [ '显示 %s 至 %s 的全部节目。'.format(dates[0], dates[dates.length - 1]) ]),
			content,
			E('div', { 'class': 'right' }, [
				E('button', { 'class': 'btn', 'click': ui.hideModal }, [ '关闭' ])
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
	}, [ '复制地址' ]);
	var playButton = E('button', {
		'class': 'btn cbi-button cbi-button-apply',
		'style': 'padding: 2px 6px;',
		'disabled': relayURL(ch, stats) ? null : 'disabled',
		'click': function() { return playRelayURL(ch, stats); }
	}, [ '立即播放' ]);
	var nameButton = E('button', {
		'class': 'btn cbi-button cbi-button-neutral',
		'style': 'padding: 2px 6px; font-weight: 600;',
		'click': function() { return showChannelSchedule(ch, date, stats); }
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

function renderProgram(ch, program, stats) {
	var children = [
		E('strong', [ program.title || '-' ]),
		E('br'),
		E('small', [ '%s - %s'.format(formatTime(program.start), formatTime(program.stop)) ])
	];
	if (program.canReplay && ch.id && program.startCompact && program.stopCompact) {
		var playBtn = E('button', {
			'class': 'btn cbi-button cbi-button-apply',
			'style': 'margin-left: 6px; padding: 1px 5px; font-size: 11px;',
			'click': function() { window.open(replayPlayerURL(ch, program, stats), 'multicast_relay_player', 'noopener'); }
		}, [ '回看' ]);
		var copyBtn = E('button', {
			'class': 'btn cbi-button cbi-button-neutral',
			'style': 'margin-left: 4px; padding: 1px 5px; font-size: 11px;',
			'click': function() {
				var u = replayHLSURL(ch, program, stats);
				return writeClipboard(u).then(function() {
					ui.addNotification(null, E('p', [ '已复制回放地址：%s'.format(u) ]), 'info');
				});
			}
		}, [ '复制回放' ]);
		children.push(E('div', { 'style': 'margin-top: 4px;' }, [ playBtn, copyBtn ]));
	}
	return E('div', {
		'style': 'margin-bottom: 6px; padding: 4px; border-left: 3px solid #37c; background: rgba(51, 119, 204, 0.08);',
		'title': program.desc || ''
	}, children);
}

function renderNavigation(date, page, totalChannels) {
	var totalPages = Math.max(1, Math.ceil((totalChannels || 0) / PAGE_SIZE));
	var input = E('input', {
		'type': 'date',
		'value': date,
		'change': function(ev) {
			if (ev.target.value)
				navigate(ev.target.value, 1);
		}
	});

	return E('div', { 'class': 'cbi-section', 'style': 'display: flex; gap: 8px; flex-wrap: wrap; align-items: center;' }, [
		E('button', {
			'class': 'btn cbi-button',
			'click': function() { navigate(addDays(date, -1), page); }
		}, [ '前一天' ]),
		E('button', {
			'class': 'btn cbi-button cbi-button-apply',
			'click': function() { navigate(formatDate(new Date()), 1); }
		}, [ '今天' ]),
		E('button', {
			'class': 'btn cbi-button',
			'click': function() { navigate(addDays(date, 1), page); }
		}, [ '后一天' ]),
		input,
		E('span', { 'style': 'margin-left: 16px;' }, [
			E('button', {
				'class': 'btn cbi-button',
				'disabled': page <= 1 ? 'disabled' : null,
				'click': function() { navigate(date, page - 1); }
			}, [ '上一页' ]),
			' ',
			E('span', [ '第 %d / %d 页（共 %d 个频道）'.format(page, totalPages, totalChannels || 0) ]),
			' ',
			E('button', {
				'class': 'btn cbi-button',
				'disabled': page >= totalPages ? 'disabled' : null,
				'click': function() { navigate(date, page + 1); }
			}, [ '下一页' ])
		])
	]);
}

function renderGuide(guide, stats, date) {
	var channels = guide.channels || [];
	if (!channels.length)
		return E('p', [ E('em', [ '暂无节目单数据。' ]) ]);

	var header = [ E('th', { 'style': 'min-width: 160px;' }, [ '频道' ]) ];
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
				buckets[h].length ? buckets[h].map(function(p) { return renderProgram(ch, p, stats); }) : [ E('span', { 'class': 'hide-open' }, [ '-' ]) ]));
		}
		rows.push(E('tr', cells));
	});

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ '节目单时间轴（点击频道名查看近 7 天全部节目与回放）' ]),
		E('div', { 'style': 'overflow-x: auto;' }, [
			E('table', { 'class': 'table' }, rows)
		])
	]);
}

return view.extend({
	load: function() {
		var date = selectedDate();
		var page = selectedPage();
		return Promise.all([ callGuide(date, '', page, PAGE_SIZE), callStats() ]);
	},

	render: function(data) {
		var guide = data[0] || {};
		var stats = data[1] || {};
		var date = guide.date || selectedDate();
		var page = guide.page || selectedPage();
		var totalChannels = guide.totalChannels || (guide.channels || []).length;
		return E('div', {}, [
			E('h2', [ 'IPTV 组播中继 - 节目指南与回放' ]),
			renderNavigation(date, page, totalChannels),
			renderGuide(guide, stats, date)
		]);
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
