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

var callCredentials = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'sniff_credentials',
	expect: { '': {} }
});

var callImport = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'sniff_import',
	params: [ 'path' ],
	expect: { '': {} }
});

var callCandidates = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'sniff_candidates',
	expect: { candidates: [] }
});

var callCandidate = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'sniff_candidate',
	params: [ 'id' ],
	expect: { '': {} }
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
	}, [ '启动抓包' ]);

	var stop = E('button', {
		'class': 'btn cbi-button cbi-button-remove',
		'click': ui.createHandlerFn(this, function() {
			return callStop().then(function() { window.location.reload(); });
		})
	}, [ '停止抓包' ]);

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ '官方机顶盒 HTTP 被动嗅探与密钥自动提取' ]),
		E('table', { 'class': 'table' }, [
			E('tr', [ E('th', [ '启用 / 运行状态' ]), E('td', [ '%s / %s'.format(status.enabled ? '已启用' : '未启用', status.running ? '运行中' : '已停止') ]) ]),
			E('tr', [ E('th', [ '监听接口' ]), E('td', [ status.interface || '-' ]) ]),
			E('tr', [ E('th', [ '自动提取并同步密钥' ]), E('td', [ status.autoExtractCreds ? '已启用' : '未启用' ]) ]),
			E('tr', [ E('th', [ '已解析 HTTP / 候选接口数' ]), E('td', [ '%d / %d'.format(status.httpRecords || 0, status.candidateCount || 0) ]) ]),
			E('tr', [ E('th', [ '凭据自动更新次数' ]), E('td', [ '%d 次（最近：%s）'.format(status.credentialUpdates || 0, fmtTime(status.lastCredentialAt)) ]) ]),
			E('tr', [ E('th', [ '最近捕获时间' ]), E('td', [ fmtTime(status.lastCandidateAt) ]) ]),
			E('tr', [ E('th', [ '最近错误' ]), E('td', [ status.lastError || '-' ]) ])
		]),
		E('p', [ start, ' ', stop ])
	]);
}

function renderKVRows(title, obj) {
	var keys = Object.keys(obj || {}).sort();
	if (!keys.length)
		return [];
	return keys.map(function(k) {
		return E('tr', [
			E('td', [ title ]),
			E('td', [ E('code', [ k ]) ]),
			E('td', { 'style': 'overflow-wrap: anywhere;' }, [ String(obj[k]) ])
		]);
	});
}

function renderCredentials(creds) {
	var rows = [ E('tr', [
		E('th', [ '分组' ]),
		E('th', [ '字段名' ]),
		E('th', [ '提取值（敏感密钥已脱敏显示）' ])
	]) ];
	rows = rows
		.concat(renderKVRows('鉴权 (auth)', creds.auth))
		.concat(renderKVRows('账号 (user)', creds.user))
		.concat(renderKVRows('机顶盒 (stb)', creds.stb))
		.concat(renderKVRows('接口地址 (endpoints)', creds.endpoints))
		.concat(renderKVRows('运营商 (operator)', creds.operator));

	var pathInput = E('input', {
		'type': 'text',
		'class': 'cbi-input-text',
		'placeholder': '/tmp/stb.pcapng',
		'style': 'min-width: 280px;'
	});
	var importBtn = E('button', {
		'class': 'btn cbi-button cbi-button-apply',
		'click': ui.createHandlerFn(this, function() {
			var p = (pathInput.value || '').trim();
			if (!p)
				return;
			return callImport(p).then(function(res) {
				ui.addNotification(null, E('p', [ '离线导入完成：解析 %d 条 HTTP 交互，识别 %d 个候选接口'.format((res && res.exchangesParsed) || 0, (res && res.candidatesAdded) || 0) ]), 'info');
				window.setTimeout(function() { window.location.reload(); }, 800);
			});
		})
	}, [ '导入 PCAP / PCAPNG' ]);

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ '自动提取的机顶盒凭据与运营商地址' ]),
		E('p', [ '最近更新：%s ｜ 来源：%s'.format(fmtTime(creds.updatedAt), creds.lastSource || '-') ]),
		rows.length > 1 ? E('table', { 'class': 'table' }, rows) : E('p', [ E('em', [ '暂未提取到机顶盒凭据。打开官方机顶盒切台即可自动捕获，或在下方导入离线抓包文件。' ]) ]),
		E('div', { 'style': 'margin-top: 10px; display: flex; gap: 8px; align-items: center; flex-wrap: wrap;' }, [
			E('span', [ '离线抓包文件路径：' ]),
			pathInput,
			importBtn
		])
	]);
}

function renderEvidence(items) {
	if (!items || !items.length)
		return '-';
	return E('ul', items.map(function(item) { return E('li', [ item ]); }));
}

function showCandidateDetail(id) {
	return callCandidate(id).then(function(c) {
		c = c || {};
		var req = c.request || {};
		var resp = c.response || {};
		ui.showModal('候选接口详情', [
			E('h4', [ '识别依据' ]),
			renderEvidence(c.classification && c.classification.evidence),
			E('h4', [ '请求内容' ]),
			E('pre', { 'style': 'white-space: pre-wrap; max-height: 220px; overflow: auto;' }, [
				(req.method || '') + ' ' + (req.url || '') + '\n\n' + (req.bodySample || '')
			]),
			E('h4', [ '响应样本' ]),
			E('pre', { 'style': 'white-space: pre-wrap; max-height: 300px; overflow: auto;' }, [ resp.bodySample || '-' ]),
			E('h4', [ '敏感字段' ]),
			E('p', [ (c.privacy && c.privacy.sensitiveFields && c.privacy.sensitiveFields.join(', ')) || '-' ]),
			E('div', { 'class': 'right' }, [
				E('button', { 'class': 'btn', 'click': ui.hideModal }, [ '关闭' ])
			])
		]);
	}).catch(function(err) {
		ui.addNotification(null, E('p', [ err.message || err ]), 'error');
	});
}

function renderCandidateDetail(c) {
	return E('button', {
		'class': 'btn cbi-button cbi-button-neutral',
		'click': function() { return showCandidateDetail(c.id); }
	}, [ '查看详情' ]);
}

function renderCandidates(candidates) {
	var rows = [ E('tr', [
		E('th', [ '接口类型' ]),
		E('th', [ '置信度' ]),
		E('th', [ '接口 URL' ]),
		E('th', [ '最近捕获' ]),
		E('th', [ '详情' ])
	]) ];

	(candidates || []).forEach(function(c) {
		rows.push(E('tr', [
			E('td', [ (c.classification && c.classification.type) || '未知' ]),
			E('td', [ confidence(c.classification && c.classification.confidence) ]),
			E('td', { 'style': 'max-width: 420px; overflow-wrap: anywhere;' }, [ c.request.url || '-' ]),
			E('td', [ fmtTime(c.lastSeen) ]),
			E('td', [ renderCandidateDetail(c) ])
		]));
	});

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ '捕获的候选业务接口' ]),
		candidates && candidates.length ? E('table', { 'class': 'table' }, rows) : E('p', [ E('em', [ '暂未捕获到候选接口。' ]) ])
	]);
}

function renderTemplates(templates) {
	var rows = [ E('tr', [
		E('th', [ '模板名称' ]),
		E('th', [ '更新时间' ]),
		E('th', [ '含私密参数' ]),
		E('th', [ '操作' ])
	]) ];

	(templates || []).forEach(function(t) {
		var preview = E('button', {
			'class': 'btn cbi-button',
			'click': ui.createHandlerFn(this, function() {
				return callGenerate(t.name, true).then(function(result) {
					ui.showModal('生成的 Provider 预览', [
						E('h4', [ 'provider.js' ]),
						E('pre', { 'style': 'max-height: 40vh; overflow: auto;' }, [ result.providerJs || '-' ]),
						E('h4', [ 'models.json' ]),
						E('pre', { 'style': 'max-height: 25vh; overflow: auto;' }, [ result.modelsJson || '-' ]),
						E('div', { 'class': 'right' }, [ E('button', { 'class': 'btn', 'click': ui.hideModal }, [ '关闭' ]) ])
					]);
				});
			})
		}, [ '预览' ]);

		rows.push(E('tr', [
			E('td', [ t.name || '-' ]),
			E('td', [ fmtTime(t.updatedAt) ]),
			E('td', [ t.hasPrivate ? '是' : '否' ]),
			E('td', [ preview ])
		]));
	});

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ '已保存的模板' ]),
		templates && templates.length ? E('table', { 'class': 'table' }, rows) : E('p', [ E('em', [ '暂无已保存模板。' ]) ])
	]);
}

return view.extend({
	load: function() {
		return Promise.all([
			callStatus(),
			callCredentials(),
			callCandidates(),
			callTemplates()
		]);
	},

	render: function(data) {
		return E('div', {}, [
			E('h2', [ 'IPTV 组播中继 - 抓包嗅探与密钥自动提取' ]),
			E('p', [ '在官方机顶盒接口上被动重组 TCP/HTTP 通信并解压 gzip 响应，当运营商轮换 Token 或签名密钥时自动提取并热更新配置。' ]),
			renderStatus(data[0] || {}),
			renderCredentials(data[1] || {}),
			renderCandidates(data[2] || []),
			renderTemplates(data[3] || [])
		]);
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
