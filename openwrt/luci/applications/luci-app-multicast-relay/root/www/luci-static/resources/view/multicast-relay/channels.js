'use strict';
'require view';
'require rpc';
'require ui';
'require dom';

var PAGE_SIZE = 25;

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

function codecSummary(ch) {
	var codec = (ch && ch.codec) || {};
	var parts = [];
	if (codec.videoCodec)
		parts.push(codec.videoCodec.toUpperCase());
	else if (codec.hasVideo)
		parts.push('视频');
	if (codec.audioCodec)
		parts.push(codec.audioCodec.toUpperCase());
	else if (codec.hasAudio)
		parts.push('音频');
	if (parts.length)
		return parts.join(' / ');
	if (ch.scanStatus == 'pending')
		return '探测中…';
	if (ch.scanStatus == 'timeout')
		return '探测超时';
	if (ch.scanStatus == 'error')
		return ch.scanError ? '探测失败：%s'.format(ch.scanError) : '探测失败';
	return '-';
}

function renderName(ch, stats) {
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
	return E('div', { 'style': 'display: flex; align-items: center; gap: 10px; min-width: 260px;' }, [
		renderIcon(ch.logo, stats),
		E('span', { 'style': 'font-weight: 600;' }, [ ch.name || '-' ]),
		copyButton,
		playButton
	]);
}

function extractCategories(channels) {
	var seen = {};
	var list = [];
	(channels || []).forEach(function(ch) {
		String(ch.category || '').split(' / ').forEach(function(cat) {
			cat = cat.trim();
			if (!cat || seen[cat])
				return;
			seen[cat] = true;
			list.push(cat);
		});
	});
	return list.sort();
}

return view.extend({
	load: function() {
		return Promise.all([ callChannels(), callStats() ]);
	},

	render: function(data) {
		var allChannels = data[0] || [];
		var stats = data[1] || {};
		var state = { category: '', query: '', page: 1 };

		var categories = extractCategories(allChannels);
		var catSelect = E('select', { 'class': 'cbi-input-select' },
			[ E('option', { 'value': '' }, [ '全部分组' ]) ].concat(
				categories.map(function(cat) { return E('option', { 'value': cat }, [ cat ]); })
			)
		);
		var searchInput = E('input', {
			'type': 'text',
			'class': 'cbi-input-text',
			'placeholder': '搜索频道名称或 ID…',
			'style': 'min-width: 220px;'
		});

		var tableHost = E('div', {});

		function renderList() {
			var filtered = allChannels.filter(function(ch) {
				if (state.category && String(ch.category || '').split(' / ').indexOf(state.category) < 0)
					return false;
				if (state.query) {
					var hay = [ ch.name, ch.id, ch.category, ch.url ].join(' ').toLowerCase();
					if (hay.indexOf(state.query) < 0)
						return false;
				}
				return true;
			});

			var totalPages = Math.max(1, Math.ceil(filtered.length / PAGE_SIZE));
			if (state.page > totalPages)
				state.page = totalPages;
			var startIdx = (state.page - 1) * PAGE_SIZE;
			var slice = filtered.slice(startIdx, startIdx + PAGE_SIZE);

			var rows = [ E('tr', [
				E('th', [ '分组' ]),
				E('th', [ '频道 ID' ]),
				E('th', [ '频道名称' ]),
				E('th', [ '编码格式' ]),
				E('th', [ '组播地址' ])
			]) ];

			slice.forEach(function(ch) {
				rows.push(E('tr', [
					E('td', [ ch.category || '-' ]),
					E('td', [ ch.id || '-' ]),
					E('td', [ renderName(ch, stats) ]),
					E('td', [ codecSummary(ch) ]),
					E('td', [ E('code', [ ch.url || '-' ]) ])
				]));
			});

			var pager = E('div', { 'style': 'margin: 10px 0; display: flex; gap: 8px; align-items: center;' }, [
				E('button', {
					'class': 'btn cbi-button',
					'disabled': state.page <= 1 ? 'disabled' : null,
					'click': function() { state.page--; renderList(); }
				}, [ '上一页' ]),
				E('span', [ '第 %d / %d 页（当前显示 %d / 共 %d 个频道）'.format(state.page, totalPages, slice.length, filtered.length) ]),
				E('button', {
					'class': 'btn cbi-button',
					'disabled': state.page >= totalPages ? 'disabled' : null,
					'click': function() { state.page++; renderList(); }
				}, [ '下一页' ])
			]);

			dom.content(tableHost, [
				pager,
				tableOrEmpty(slice.length ? rows : [], '没有匹配筛选条件的频道。')
			]);
		}

		catSelect.addEventListener('change', function() {
			state.category = catSelect.value;
			state.page = 1;
			renderList();
		});
		searchInput.addEventListener('input', function() {
			state.query = searchInput.value.trim().toLowerCase();
			state.page = 1;
			renderList();
		});

		renderList();

		return E('div', {}, [
			E('h2', [ 'IPTV 组播中继 - 频道列表' ]),
			E('div', { 'class': 'cbi-section' }, [
				E('div', { 'style': 'display: flex; gap: 10px; align-items: center; flex-wrap: wrap; margin-bottom: 10px;' }, [
					catSelect,
					searchInput,
					E('span', { 'style': 'color: #666;' }, [ '总频道数：%d'.format(allChannels.length) ])
				]),
				tableHost
			])
		]);
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
