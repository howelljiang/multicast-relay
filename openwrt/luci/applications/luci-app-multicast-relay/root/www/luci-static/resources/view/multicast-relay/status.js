'use strict';
'require view';
'require rpc';
'require ui';

var UI_VERSION = '2.0.0';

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

var callFFmpegJobs = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'ffmpeg_jobs',
	expect: { jobs: [] }
});

var callFFmpegProfiles = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'ffmpeg_profiles',
	expect: { profiles: [] }
});

var callIGMPStatus = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'igmp_status',
	expect: { '': {} }
});

var callIGMPStart = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'igmp_start',
	expect: { '': {} }
});

var callIGMPStop = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'igmp_stop',
	expect: { '': {} }
});

var callFFmpegCaps = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'ffmpeg_capabilities',
	expect: { '': {} }
});

var callSTRMSync = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'strm_sync',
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
		return '%d小时 %d分 %d秒'.format(h, m, s);
	if (m > 0)
		return '%d分 %d秒'.format(m, s);
	return '%d秒'.format(s);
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
	return ok ? Promise.resolve() : Promise.reject(new Error('复制失败'));
}

function copyURL(url) {
	return writeClipboard(url).then(function() {
		ui.addNotification(null, E('p', [ '已复制地址：%s'.format(url) ]), 'info');
	}).catch(function(err) {
		ui.addNotification(null, E('p', [ err.message || err ]), 'error');
	});
}

function tableOrEmpty(rows, emptyText) {
	if (!rows || !rows.length)
		return E('p', [ E('em', [ emptyText ]) ]);
	return E('table', { 'class': 'table' }, rows);
}

function renderSummary(stats, caps) {
	var hwDesc = '未检测到本地 FFmpeg';
	if (caps && caps.available) {
		hwDesc = '%s（%s，DRM：%s，VAAPI：%s，QSV：%s）'.format(
			caps.recommendedMode || '仅直通',
			caps.ffmpegPath || '-',
			caps.drmDevicePresent ? '正常' : '无',
			caps.vaapiAvailable ? '支持' : '不支持',
			caps.qsvAvailable ? '支持' : '不支持'
		);
	}
	var rows = [
		E('tr', [ E('th', [ '服务状态' ]), E('td', [ stats.serviceRunning ? '运行中' : '已停止' ]) ]),
		E('tr', [ E('th', [ '监听地址' ]), E('td', [ stats.listenAddr || '-' ]) ]),
		E('tr', [ E('th', [ '组播上游接口' ]), E('td', [ stats.multicastInterface || '<系统默认>' ]) ]),
		E('tr', [ E('th', [ '当前运营商 Provider' ]), E('td', [ stats.activeProvider || 'default' ]) ]),
		E('tr', [ E('th', [ '本地硬件解码 / 转码' ]), E('td', [ hwDesc ]) ]),
		E('tr', [ E('th', [ '当前 HTTP 播放客户端' ]), E('td', [ '%s / %s'.format(stats.rawHTTPClients || 0, stats.maxClients || 0) ]) ]),
		E('tr', [ E('th', [ '共享中继流数量' ]), E('td', [ stats.activeStreams || 0 ]) ])
	];
	if (stats.error)
		rows.push(E('tr', [ E('th', [ '错误信息' ]), E('td', [ stats.error ]) ]));

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ '运行概览' ]),
		E('table', { 'class': 'table' }, rows)
	]);
}

function renderIGMPStatus(igmp) {
	var groups = (igmp && igmp.activeGroups) || [];
	var groupText = groups.length
		? groups.map(function(g) { return g.group; }).join(', ')
		: '无（等待官方机顶盒切台加入组播）';

	var startBtn = E('button', {
		'class': 'btn cbi-button cbi-button-apply',
		'click': ui.createHandlerFn(this, function() {
			return callIGMPStart().then(function() { window.location.reload(); });
		})
	}, [ '启动 IGMP 代理' ]);

	var stopBtn = E('button', {
		'class': 'btn cbi-button cbi-button-remove',
		'click': ui.createHandlerFn(this, function() {
			return callIGMPStop().then(function() { window.location.reload(); });
		})
	}, [ '停止 IGMP 代理' ]);

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ '官方机顶盒 IGMP 组播代理（共存转发）' ]),
		E('table', { 'class': 'table' }, [
			E('tr', [ E('th', [ '启用 / 运行状态' ]), E('td', [ '%s / %s'.format(igmp.enabled ? '已启用' : '未启用', igmp.running ? '运行中' : '已停止') ]) ]),
			E('tr', [ E('th', [ '上游 -> 机顶盒网口' ]), E('td', [ '%s -> %s'.format(igmp.upstreamInterface || '-', igmp.downstreamInterface || '-') ]) ]),
			E('tr', [ E('th', [ '机顶盒活跃组播组' ]), E('td', [ groupText ]) ]),
			E('tr', [ E('th', [ 'IGMP 统计' ]), E('td', [ '查询：%d | 加组：%d | 离组：%d | 转发路由：%d | 重连：%d'.format(
				igmp.queriesSent || 0, igmp.reportsReceived || 0, igmp.leavesReceived || 0, igmp.mfcRoutesInstalled || 0, igmp.reconnects || 0
			) ]) ]),
			E('tr', [ E('th', [ '最近错误' ]), E('td', [ igmp.lastError || '-' ]) ])
		]),
		E('p', [ startBtn, ' ', stopBtn ])
	]);
}

function renderServiceURLs(stats, profiles) {
	var base = relayBase(stats);
	var rows = [ E('tr', [ E('th', [ '客户端 / 用途' ]), E('th', [ '地址 / 路径' ]), E('th', [ '操作' ]) ]) ];
	var items = [
		{ name: 'Jellyfin 推荐列表（4K 原画直通 + 普通频道硬件转码 + 7天回看）', url: '%s/playlist-transcode.m3u'.format(base) },
		{ name: 'VLC / 原画直出列表（全频道 MPEG-TS 直通 + 回看）', url: '%s/playlist.m3u'.format(base) },
		{ name: 'Jellyfin / 第三方 XMLTV 节目单（EPG）', url: '%s/epg.xml'.format(base) },
		{ name: 'FFmpeg 重封装列表（Remux MPEG-TS）', url: '%s/playlist-ffmpeg.m3u'.format(base) },
		{ name: 'VLC 7天回放节目单列表', url: '%s/playlist-replay.m3u'.format(base) }
	];

	(profiles || []).forEach(function(profile) {
		if (!profile || !profile.name)
			return;
		items.push({
			name: 'HLS 转码模板：' + (profile.label || profile.name),
			url: '%s/%s.m3u'.format(base, profile.name)
		});
	});

	items.forEach(function(item) {
		var button = E('button', {
			'class': 'btn cbi-button cbi-button-neutral',
			'click': function() { return copyURL(item.url); }
		}, [ '复制' ]);
		rows.push(E('tr', [
			E('td', [ item.name ]),
			E('td', [ E('code', [ item.url ]) ]),
			E('td', [ button ])
		]));
	});

	if (stats.strmDir) {
		var syncBtn = E('button', {
			'class': 'btn cbi-button cbi-button-apply',
			'click': ui.createHandlerFn(this, function() {
				return callSTRMSync().then(function(res) {
					ui.addNotification(null, E('p', [ 'STRM 回放媒体库同步完成：共 %d 个文件（目录：%s）'.format((res && res.strmFiles) || 0, (res && res.strmDir) || stats.strmDir) ]), 'info');
				});
			})
		}, [ '立即同步 STRM' ]);
		rows.push(E('tr', [
			E('td', [ 'Jellyfin STRM 回放媒体库目录' ]),
			E('td', [ E('code', [ stats.strmDir + (stats.strmEnabled ? '（已启用自动同步）' : '（未启用）') ]) ]),
			E('td', [ syncBtn ])
		]));
	}

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ 'Jellyfin 与 VLC 接入地址' ]),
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
	}, [ '立即刷新频道与节目单' ]);

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ '频道列表 / EPG 定时刷新' ]),
		E('table', { 'class': 'table' }, [
			E('tr', [ E('th', [ '当前状态' ]), E('td', [ status.running ? '刷新中' : '空闲' ]) ]),
			E('tr', [ E('th', [ '数据来源' ]), E('td', [ status.source || '-' ]) ]),
			E('tr', [ E('th', [ '上次开始时间' ]), E('td', [ status.lastStart ? new Date(status.lastStart).toLocaleString() : '-' ]) ]),
			E('tr', [ E('th', [ '上次完成时间' ]), E('td', [ status.lastEnd ? new Date(status.lastEnd).toLocaleString() : '-' ]) ]),
			E('tr', [ E('th', [ '上次结果' ]), E('td', [ status.lastSuccess ? '成功' : '未成功' ]) ]),
			E('tr', [ E('th', [ '频道数量' ]), E('td', [ status.channelCount || 0 ]) ]),
			E('tr', [ E('th', [ 'EPG 获取统计' ]), E('td', [ '成功 %s / 失败 %s'.format(status.epgSuccess || 0, status.epgFailed || 0) ]) ]),
			E('tr', [ E('th', [ 'STRM 回放文件数' ]), E('td', [ status.strmFiles || 0 ]) ]),
			E('tr', [ E('th', [ '错误信息' ]), E('td', [ status.lastError || '-' ]) ])
		]),
		E('p', [ button ])
	]);
}

function renderFFmpegJobs(jobs) {
	var rows = [ E('tr', [
		E('th', [ '执行器' ]),
		E('th', [ '模板' ]),
		E('th', [ '模式' ]),
		E('th', [ '源地址' ]),
		E('th', [ '运行时长' ]),
		E('th', [ 'PID' ]),
		E('th', [ '输入流' ])
	]) ];

	(jobs || []).forEach(function(job) {
		if (job.error) {
			rows.push(E('tr', [
				E('td', [ job.executor || '-' ]),
				E('td', { 'colspan': 6 }, [ job.error ])
			]));
			return;
		}
		rows.push(E('tr', [
			E('td', [ job.executor || '-' ]),
			E('td', [ job.profile || '-' ]),
			E('td', [ job.mode || '-' ]),
			E('td', [ job.source || '-' ]),
			E('td', [ job.duration || '-' ]),
			E('td', [ job.pid || '-' ]),
			E('td', { 'style': 'max-width: 360px; overflow-wrap: anywhere;' }, [ job.input || '-' ])
		]));
	});

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ '活跃硬件转码 / FFmpeg 任务' ]),
		tableOrEmpty(jobs && jobs.length ? rows : [], '当前无正在运行的转码任务。')
	]);
}

function renderClients(clients) {
	var rows = [ E('tr', [
		E('th', [ '频道' ]),
		E('th', [ '组播流' ]),
		E('th', [ '客户端 IP' ]),
		E('th', [ '接口路径' ]),
		E('th', [ '播放时长' ]),
		E('th', [ '已发送流量' ]),
		E('th', [ '客户端标识' ]),
		E('th', [ '操作' ])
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
		}, [ '断开' ]);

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
		E('h3', [ '在线 HTTP 播放客户端' ]),
		tableOrEmpty(clients && clients.length ? rows : [], '当前无在线播放客户端。')
	]);
}

function renderStreams(streams) {
	var rows = [ E('tr', [
		E('th', [ '流标识' ]),
		E('th', [ '地址' ]),
		E('th', [ '订阅数' ]),
		E('th', [ '已读取流量' ])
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
		E('h3', [ '共享 WebSocket / HLS 中继流' ]),
		tableOrEmpty(streams && streams.length ? rows : [], '当前无共享中继流。')
	]);
}

return view.extend({
	load: function() {
		return Promise.all([
			callStats(),
			callClients(),
			callStreams(),
			callRefreshStatus(),
			callFFmpegJobs(),
			callFFmpegProfiles(),
			callIGMPStatus(),
			callFFmpegCaps()
		]);
	},

	render: function(data) {
		return E('div', {}, [
			E('h2', [ 'IPTV 组播中继 - 运行状态' ]),
			E('p', { 'style': 'color: #666; font-size: 12px;' }, [ '插件版本：%s'.format(UI_VERSION) ]),
			renderSummary(data[0] || {}, data[7] || {}),
			renderIGMPStatus(data[6] || {}),
			renderServiceURLs(data[0] || {}, data[5] || {}),
			renderRefreshStatus(data[3] || {}),
			renderFFmpegJobs(data[4] || []),
			renderClients(data[1] || []),
			renderStreams(data[2] || [])
		]);
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
