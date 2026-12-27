'use strict';
'require view';
'require rpc';
'require ui';

var UI_VERSION = '2026-05-19-player-8';
var MPEGT_URL = 'https://cdn.jsdelivr.net/npm/mpegts.js@1.7.3/dist/mpegts.min.js';
var HLS_URL = 'https://cdn.jsdelivr.net/npm/hls.js@1.5.20/dist/hls.min.js';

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

var callGuide = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'guide',
	params: [ 'date' ],
	expect: { '': {} }
});


function relayBase(stats) {
	var listen = (stats && stats.listenAddr) || '0.0.0.0:8088';
	var port = '8088';
	var idx = listen.lastIndexOf(':');
	if (idx >= 0 && listen.slice(idx + 1))
		port = listen.slice(idx + 1);
	return 'http://%s:%s'.format(window.location.hostname, port);
}

function iconURL(logo, baseURL) {
	if (!logo)
		return logo;
	if (logo.indexOf('/icon/') === 0)
		return '/luci-static/multicast-relay-icons/' + encodeURIComponent(logo.slice(6)) + '.jpg';
	if (logo.charAt(0) != '/')
		return logo;
	return baseURL + logo;
}

function getStreamFromURL(url) {
	var match = String(url || '').match(/^(udp|rtp):\/\/([\d.]+):(\d+)/);
	if (!match)
		return null;
	return { proto: match[1], addr: match[2], port: match[3] };
}

function streamKey(stream) {
	return stream ? stream.proto + '://' + stream.addr + ':' + stream.port : '';
}

function formatDate(date) {
	return date.getFullYear() + '-' + String(date.getMonth() + 1).padStart(2, '0') + '-' + String(date.getDate()).padStart(2, '0');
}

function addDays(date, days) {
	var result = new Date(date.getFullYear(), date.getMonth(), date.getDate(), 0, 0, 0, 0);
	result.setDate(result.getDate() + days);
	return result;
}

function formatTime(value) {
	if (!value)
		return '--:--';
	return String(value).slice(0, 5);
}

function programTime(date, value) {
	var parts = String(value || '').split(':');
	if (parts.length < 2)
		return null;
	var h = Number(parts[0]);
	var m = Number(parts[1]);
	if (Number.isNaN(h) || Number.isNaN(m))
		return null;
	return new Date(date.getFullYear(), date.getMonth(), date.getDate(), h, m, 0, 0);
}

function parseGuideDate(value) {
	var parts = String(value || '').split('-');
	if (parts.length !== 3)
		return new Date();
	return new Date(Number(parts[0]), Number(parts[1]) - 1, Number(parts[2]), 0, 0, 0, 0);
}

function epgDateRange() {
	var today = new Date();
	var dates = [];
	for (var offset = -3; offset <= 3; offset++)
		dates.push(formatDate(addDays(today, offset)));
	return dates;
}

function isTodayDate(date) {
	return date === formatDate(new Date());
}

function dateLabel(date) {
	var today = new Date();
	var value = parseGuideDate(date);
	var diff = Math.round((value.getTime() - new Date(today.getFullYear(), today.getMonth(), today.getDate()).getTime()) / 86400000);
	if (diff === -1)
		return _('Yesterday');
	if (diff === 0)
		return _('Today');
	if (diff === 1)
		return _('Tomorrow');
	return [ _('Sun'), _('Mon'), _('Tue'), _('Wed'), _('Thu'), _('Fri'), _('Sat') ][value.getDay()] + ' ' + String(value.getMonth() + 1).padStart(2, '0') + '/' + String(value.getDate()).padStart(2, '0');
}

function loadScript(globalName, src) {
	if (window[globalName])
		return Promise.resolve(window[globalName]);
	return new Promise(function(resolve, reject) {
		var script = document.createElement('script');
		script.src = src;
		script.async = true;
		script.onload = function() {
			if (window[globalName])
				resolve(window[globalName]);
			else
				reject(new Error(src + ' loaded but unavailable'));
		};
		script.onerror = function() { reject(new Error('failed to load ' + src)); };
		document.head.appendChild(script);
	});
}

function ensureMpegTS() {
	return loadScript('mpegts', MPEGT_URL);
}

function ensureHLS() {
	return loadScript('Hls', HLS_URL);
}

function playerStyles() {
	return '.mr-player {' +
		'--mr-bg:#0d1117;--mr-sidebar-bg:#161b22;--mr-text:#c9d1d9;--mr-accent:#58a6ff;--mr-border:#30363d;--mr-hover:#21262d;' +
		'height:calc(100vh - 180px);min-height:620px;display:flex;background:var(--mr-bg);color:var(--mr-text);border:1px solid var(--mr-border);border-radius:6px;overflow:hidden;' +
		'}' +
		'.mr-player *{box-sizing:border-box;}' +
		'.mr-player-sidebar{width:280px;background:var(--mr-sidebar-bg);border-right:1px solid var(--mr-border);display:flex;flex-direction:column;flex-shrink:0;}' +
		'.mr-player-logo{padding:14px 16px;font-size:18px;font-weight:700;border-bottom:1px solid var(--mr-border);color:var(--mr-accent);}' +
		'.mr-player-version{padding:0 16px 10px;color:#8b949e;font-size:12px;border-bottom:1px solid var(--mr-border);}' +
		'.mr-channel-controls{padding:12px;display:flex;gap:6px;border-bottom:1px solid var(--mr-border);}' +
		'.mr-url-input{flex:1;min-width:0;padding:6px 10px;background:var(--mr-bg);border:1px solid var(--mr-border);border-radius:4px;color:var(--mr-text);font-size:12px;outline:none;}' +
		'.mr-play-button{padding:6px 12px;background:var(--mr-accent);color:#fff;border:0;border-radius:4px;cursor:pointer;font-size:12px;white-space:nowrap;}' +
		'.mr-playback-controls{padding:0 12px 12px;display:flex;align-items:center;gap:8px;border-bottom:1px solid var(--mr-border);font-size:12px;}' +
		'.mr-playback-controls label{color:#8b949e;}' +
		'.mr-playback-controls select{flex:1;padding:6px 10px;background:var(--mr-bg);border:1px solid var(--mr-border);border-radius:4px;color:var(--mr-text);font-size:12px;outline:none;}' +
		'.mr-filters{padding:12px;display:flex;flex-direction:column;gap:6px;border-bottom:1px solid var(--mr-border);}' +
		'.mr-filters select,.mr-filters input{width:100%;padding:6px 10px;background:var(--mr-bg);border:1px solid var(--mr-border);border-radius:4px;color:var(--mr-text);font-size:12px;outline:none;}' +
		'.mr-channel-list{list-style:none;overflow-y:auto;flex:1;margin:0;padding:0;}' +
		'.mr-channel-list li{padding:8px 12px;cursor:pointer;border-bottom:1px solid var(--mr-border);font-size:13px;display:flex;align-items:center;gap:8px;}' +
		'.mr-channel-list li:hover{background:var(--mr-hover);}' +
		'.mr-channel-list li.active{background:var(--mr-accent);color:#fff;}' +
		'.mr-channel-list li.empty{cursor:default;color:#8b949e;}' +
		'.mr-channel-list img{width:44px;height:30px;object-fit:contain;flex:0 0 auto;}' +
		'.mr-channel-list span{overflow:hidden;text-overflow:ellipsis;white-space:nowrap;}' +
		'.mr-player-area{flex:1;display:flex;flex-direction:column;min-width:0;}' +
		'.mr-video-container{flex:1;position:relative;background:#000;display:flex;align-items:center;justify-content:center;min-height:0;}' +
		'.mr-video{width:100%;height:100%;object-fit:contain;}' +
		'.mr-loading{position:absolute;top:50%;left:50%;transform:translate(-50%,-50%);color:#aaa;font-size:14px;}' +
		'.mr-stream-info{position:absolute;top:12px;left:12px;font-size:12px;color:rgba(255,255,255,.75);background:rgba(0,0,0,.6);padding:4px 10px;border-radius:4px;}' +
		'.mr-controls{padding:8px 16px;background:var(--mr-sidebar-bg);border-top:1px solid var(--mr-border);font-size:12px;display:flex;justify-content:space-between;gap:12px;}' +
		'.mr-status{color:#8b949e;}' +
		'.mr-stats{color:var(--mr-accent);font-family:monospace;}' +
		'.mr-epg-panel{height:204px;background:var(--mr-sidebar-bg);border-top:1px solid var(--mr-border);padding:10px 14px;flex-shrink:0;display:flex;flex-direction:column;gap:8px;}' +
		'.mr-epg-header{display:flex;align-items:center;gap:12px;flex-wrap:wrap;}' +
		'.mr-epg-title{color:var(--mr-accent);font-size:13px;font-weight:700;flex:0 0 auto;}' +
		'.mr-epg-days{display:flex;gap:6px;overflow-x:auto;flex:1;min-width:220px;padding-bottom:2px;}' +
		'.mr-epg-day{border:1px solid var(--mr-border);border-radius:999px;background:var(--mr-bg);color:var(--mr-text);cursor:pointer;font-size:12px;padding:4px 9px;white-space:nowrap;}' +
		'.mr-epg-day.active{border-color:var(--mr-accent);background:var(--mr-accent);color:#fff;}' +
		'.mr-epg-list{display:grid;grid-template-columns:repeat(auto-fill,minmax(180px,1fr));gap:8px;overflow-y:auto;padding-right:2px;}' +
		'.mr-epg-item{border:1px solid var(--mr-border);border-radius:6px;background:var(--mr-bg);padding:8px;font-size:12px;min-width:0;}' +
		'.mr-epg-item.past{opacity:.55;}' +
		'.mr-epg-item.current{border-color:var(--mr-accent);background:rgba(88,166,255,.16);}' +
		'.mr-epg-time{color:#8b949e;font-family:monospace;margin-bottom:5px;}' +
		'.mr-epg-program-title{overflow:hidden;text-overflow:ellipsis;white-space:nowrap;}' +
		'.mr-epg-empty{color:#8b949e;font-size:12px;padding:8px 0;}' +
		'@media (max-width:900px){.mr-player{height:auto;min-height:760px;flex-direction:column}.mr-player-sidebar{width:100%;max-height:42vh}.mr-channel-list{max-height:28vh}.mr-epg-panel{height:168px}}';
}

function Player(root, stats, channels) {
	this.root = root;
	this.stats = stats || {};
	this.relayBaseURL = relayBase(stats);
	this.channels = channels || [];
	this.currentStream = null;
	this.currentChannelKey = '';
	this.player = null;
	this.hlsPlayer = null;
	this.statsTimer = null;
	this.retryTimer = null;
	this.retryCount = 0;
	this.playSerial = 0;
	this.activePlaybackMode = 'direct';
	this.autoFallbackUsed = false;
	this.stallTimer = null;
	this.lastPlaybackTime = 0;
	this.lastPlaybackProgressAt = Date.now();
	this.lastConnectAt = 0;
	this.isReconnecting = false;
	this.firstFrameSeen = false;
	this.lastResumeAttemptAt = 0;
	this.mseErrorTimer = null;
	this.startupGraceMS = 20000;
	this.playbackStallMS = 18000;
	this.stallConfirmMS = 12000;
	this.pausedReconnectMS = 8000;
	this.resumeAttemptMS = 3000;
	this.fatalMSEReconnectMS = 1000;
	this.teardownGraceMS = 400;
	this.epgSelectedDate = formatDate(new Date());
	this.epgGuideCache = {};
	this.epgLoadingDate = '';
	this.elements = {};
}

Player.prototype.el = function(name) {
	return this.elements[name];
};

Player.prototype.render = function() {
	this.root.appendChild(E('style', [ playerStyles() ]));
	var app = E('div', { 'class': 'mr-player' }, [
		E('aside', { 'class': 'mr-player-sidebar' }, [
			E('div', { 'class': 'mr-player-logo' }, [ _('IPTV Player') ]),
			E('div', { 'class': 'mr-player-version' }, [ _('LuCI Player version: %s').format(UI_VERSION) ]),
			E('div', { 'class': 'mr-channel-controls' }, [
				E('input', { 'class': 'mr-url-input', 'type': 'text', 'placeholder': 'udp://239.1.1.1:5000', 'autocomplete': 'off' }),
				E('button', { 'class': 'mr-play-button' }, [ _('Play') ])
			]),
			E('div', { 'class': 'mr-playback-controls' }, [
				E('label', [ _('Mode') ]),
				E('select', {}, [
					E('option', { 'value': 'auto' }, [ _('Auto') ]),
					E('option', { 'value': 'hls' }, [ _('Best Compatibility') ]),
					E('option', { 'value': 'direct' }, [ _('Low Latency') ]),
					E('option', { 'value': 'remux' }, [ _('Remux') ]),
					E('option', { 'value': 'transcode' }, [ _('Transcode') ])
				])
			]),
			E('div', { 'class': 'mr-filters' }, [
				E('select'),
				E('input', { 'type': 'search', 'placeholder': _('Search channel'), 'autocomplete': 'off' })
			]),
			E('ul', { 'class': 'mr-channel-list' })
		]),
		E('main', { 'class': 'mr-player-area' }, [
			E('div', { 'class': 'mr-video-container' }, [
				E('video', { 'class': 'mr-video', 'autoplay': '', 'playsinline': '', 'controls': '' }),
				E('div', { 'class': 'mr-loading', 'style': 'display:none' }, [ _('Connecting...') ]),
				E('div', { 'class': 'mr-stream-info' })
			]),
			E('div', { 'class': 'mr-controls' }, [
				E('span', { 'class': 'mr-status' }, [ _('Waiting for stream...') ]),
				E('span', { 'class': 'mr-stats' })
			]),
			E('div', { 'class': 'mr-epg-panel' }, [
				E('div', { 'class': 'mr-epg-header' }, [
					E('div', { 'class': 'mr-epg-title' }, [ _('Program Guide') ]),
					E('div', { 'class': 'mr-epg-days' })
				]),
				E('div', { 'class': 'mr-epg-list' })
			])
		])
	]);
	this.root.appendChild(app);

	this.elements.video = app.querySelector('video');
	this.elements.loading = app.querySelector('.mr-loading');
	this.elements.status = app.querySelector('.mr-status');
	this.elements.streamInfo = app.querySelector('.mr-stream-info');
	this.elements.urlInput = app.querySelector('.mr-url-input');
	this.elements.playbackMode = app.querySelector('.mr-playback-controls select');
	this.elements.stats = app.querySelector('.mr-stats');
	this.elements.categoryFilter = app.querySelector('.mr-filters select');
	this.elements.channelSearch = app.querySelector('.mr-filters input');
	this.elements.channelList = app.querySelector('.mr-channel-list');
	this.elements.epgTitle = app.querySelector('.mr-epg-title');
	this.elements.epgDays = app.querySelector('.mr-epg-days');
	this.elements.epgList = app.querySelector('.mr-epg-list');
	this.bindEvents();
	this.updateCategoryFilter();
	this.renderChannelList();
	this.playInitialChannel();
};

Player.prototype.bindEvents = function() {
	var self = this;
	this.el('video').addEventListener('error', function() {
		console.error('video error:', self.playbackDiagnostics());
		if (!self.currentStream)
			return;
		self.scheduleFatalReconnect(self.currentStream, 'video media error');
	});
	this.el('video').addEventListener('stalled', function() {
		if (!self.currentStream || self.stallTimer)
			return;
		self.el('status').textContent = _('Stream stalled, monitoring playback...');
		self.stallTimer = window.setTimeout(function() {
			self.stallTimer = null;
			if (self.currentStream && self.msSincePlaybackProgress() > self.stallConfirmMS)
				self.reconnect(self.currentStream, 'stream stalled');
		}, self.stallConfirmMS);
	});
	this.el('video').addEventListener('timeupdate', function() { self.markPlaybackProgress(); });
	this.el('video').addEventListener('playing', function() { self.markPlaybackProgress(); });
	this.el('video').addEventListener('canplay', function() { self.markPlaybackProgress(); });
	this.el('video').addEventListener('loadeddata', function() { self.markPlaybackProgress(); });
	this.el('video').addEventListener('progress', function() { self.markPlaybackProgress(); });
	this.el('video').addEventListener('click', function() {
		var playPromise = self.el('video').play();
		if (playPromise)
			playPromise.catch(function(err) { console.warn('manual play failed:', err); });
	});
	this.root.querySelector('.mr-play-button').addEventListener('click', function() {
		var url = self.el('urlInput').value.trim();
		if (!url)
			return;
		var stream = getStreamFromURL(url) || self.streamFromRelayURL(url);
		if (!stream) {
			self.el('status').textContent = _('Invalid stream URL format');
			return;
		}
		self.playStream(stream, true);
	});
	this.el('urlInput').addEventListener('keydown', function(e) {
		if (e.key === 'Enter')
			self.root.querySelector('.mr-play-button').click();
	});
	this.el('categoryFilter').addEventListener('change', function() { self.renderChannelList(); });
	this.el('channelSearch').addEventListener('input', function() { self.renderChannelList(); });
	this.el('playbackMode').addEventListener('change', function() {
		if (self.currentStream)
			self.playStream(self.currentStream, false);
	});
};

Player.prototype.getChannelByID = function(id) {
	for (var i = 0; i < this.channels.length; i++)
		if (this.channels[i].id === id)
			return this.channels[i];
	return null;
};

Player.prototype.resolveChannelID = function(id) {
	var channel = this.getChannelByID(id);
	if (!channel)
		return null;
	var stream = getStreamFromURL(channel.url || '');
	if (!stream)
		return null;
	return { channel: channel, stream: stream };
};

Player.prototype.currentChannel = function() {
	for (var i = 0; i < this.channels.length; i++) {
		var stream = getStreamFromURL(this.channels[i].url || '');
		if (streamKey(stream) === this.currentChannelKey)
			return this.channels[i];
	}
	return null;
};

Player.prototype.streamFromRelayURL = function(url) {
	try {
		var u = new URL(url, this.relayBaseURL);
		var channelMatch = u.pathname.match(/^\/channel\/([^/]+)/);
		if (channelMatch) {
			var resolved = this.resolveChannelID(decodeURIComponent(channelMatch[1]));
			return resolved && resolved.stream;
		}
		var match = u.pathname.match(/^\/(udp|rtp)\/([\d.]+):(\d+)/);
		if (!match)
			match = u.pathname.match(/^\/ts\/(udp|rtp)\/([\d.]+):(\d+)/);
		if (!match)
			return null;
		return { proto: match[1], addr: match[2], port: match[3] };
	} catch (e) {
		return null;
	}
};

Player.prototype.directTSURL = function(stream) {
	return this.relayBaseURL + '/ts/' + stream.proto + '/' + stream.addr + ':' + stream.port;
};

Player.prototype.hlsURL = function(stream) {
	return this.relayBaseURL + '/hls/' + stream.proto + '/' + stream.addr + ':' + stream.port + '/index.m3u8';
};

Player.prototype.remuxURL = function(stream) {
	return this.relayBaseURL + '/ffmpeg/' + stream.proto + '/' + stream.addr + ':' + stream.port;
};

Player.prototype.transcodeURL = function(stream) {
	return this.relayBaseURL + '/transcode/' + stream.proto + '/' + stream.addr + ':' + stream.port;
};

Player.prototype.nativeHlsSupported = function() {
	var video = this.el('video');
	return video.canPlayType('application/vnd.apple.mpegurl') || video.canPlayType('application/x-mpegURL');
};

Player.prototype.selectedPlaybackMode = function() {
	return this.el('playbackMode') ? this.el('playbackMode').value : 'auto';
};

Player.prototype.initialPlaybackMode = function() {
	var mode = this.selectedPlaybackMode();
	if (mode === 'direct' || mode === 'remux' || mode === 'transcode')
		return mode;
	return 'hls';
};

Player.prototype.usesHLS = function() {
	return this.activePlaybackMode === 'hls';
};

Player.prototype.playbackURL = function(stream) {
	if (this.activePlaybackMode === 'hls')
		return this.hlsURL(stream);
	if (this.activePlaybackMode === 'remux')
		return this.remuxURL(stream);
	if (this.activePlaybackMode === 'transcode')
		return this.transcodeURL(stream);
	return this.directTSURL(stream);
};

Player.prototype.playbackLabel = function() {
	if (this.activePlaybackMode === 'hls')
		return _('HLS');
	if (this.activePlaybackMode === 'remux')
		return _('remuxed MPEG-TS');
	if (this.activePlaybackMode === 'transcode')
		return _('transcoded MPEG-TS');
	return _('direct MPEG-TS');
};

Player.prototype.setActiveChannel = function() {
	var items = this.root.querySelectorAll('.mr-channel-list li');
	for (var i = 0; i < items.length; i++)
		items[i].classList.toggle('active', items[i].dataset.streamKey === this.currentChannelKey);
};

Player.prototype.channelMatchesFilters = function(ch) {
	var selectedCategory = this.el('categoryFilter').value;
	var query = this.el('channelSearch').value.trim().toLowerCase();
	if (selectedCategory && String(ch.category || '').split(' / ').indexOf(selectedCategory) < 0)
		return false;
	if (query) {
		var haystack = [ ch.name, ch.id, ch.category ].join(' ').toLowerCase();
		if (haystack.indexOf(query) < 0)
			return false;
	}
	return true;
};

Player.prototype.updateCategoryFilter = function() {
	var previous = this.el('categoryFilter').value;
	var categories = [];
	var seen = {};
	this.channels.forEach(function(ch) {
		String(ch.category || '').split(' / ').forEach(function(category) {
			category = category.trim();
			if (!category || seen[category])
				return;
			seen[category] = true;
			categories.push(category);
		});
	});
	categories.sort();
	this.el('categoryFilter').textContent = '';
	this.el('categoryFilter').appendChild(new Option(_('All categories'), ''));
	categories.forEach(function(category) {
		this.el('categoryFilter').appendChild(new Option(category, category));
	}, this);
	this.el('categoryFilter').value = seen[previous] ? previous : '';
};

Player.prototype.renderChannelList = function() {
	var self = this;
	var list = this.el('channelList');
	list.textContent = '';
	var filtered = this.channels.filter(function(ch) { return self.channelMatchesFilters(ch); });
	if (!filtered.length) {
		list.appendChild(E('li', { 'class': 'empty' }, [ this.channels.length ? _('No matching channels') : _('No channels') ]));
		return;
	}
	filtered.forEach(function(ch) {
		var stream = getStreamFromURL(ch.url || '');
		if (!stream)
			return;
		var item = E('li', { 'data-stream-key': streamKey(stream), 'title': ch.url || '' });
		if (ch.logo)
			item.appendChild(E('img', { 'src': iconURL(ch.logo, self.relayBaseURL), 'alt': '' }));
		item.appendChild(E('span', [ ch.name || ch.id || item.dataset.streamKey ]));
		item.addEventListener('click', function() {
			self.el('urlInput').value = ch.id ? 'channel:' + ch.id : ch.url || '';
			self.playStream(stream, true);
		});
		list.appendChild(item);
	});
	this.setActiveChannel();
};

Player.prototype.playInitialChannel = function() {
	var params = new URLSearchParams(window.location.search);
	var channelID = params.get('channel') || '';
	var url = params.get('url') || '';
	if (channelID) {
		var resolved = this.resolveChannelID(channelID);
		if (resolved) {
			this.el('urlInput').value = 'channel:' + resolved.channel.id;
			this.playStream(resolved.stream, false);
			return;
		}
	}
	if (url) {
		var stream = getStreamFromURL(url) || this.streamFromRelayURL(url);
		if (stream) {
			this.el('urlInput').value = url;
			this.playStream(stream, false);
			return;
		}
	}
	for (var i = 0; i < this.channels.length; i++) {
		var first = getStreamFromURL(this.channels[i].url || '');
		if (!first)
			continue;
		this.el('urlInput').value = this.channels[i].id ? 'channel:' + this.channels[i].id : this.channels[i].url || '';
		this.playStream(first, true);
		return;
	}
};

Player.prototype.updatePageURL = function(stream) {
	var channel = this.currentChannel();
	var url = new URL(window.location.href);
	if (channel && channel.id) {
		url.searchParams.set('channel', channel.id);
		url.searchParams.delete('url');
	} else {
		url.searchParams.set('url', streamKey(stream));
		url.searchParams.delete('channel');
	}
	window.history.replaceState(null, '', url.toString());
};

Player.prototype.renderEPGDays = function() {
	var self = this;
	var days = this.el('epgDays');
	days.textContent = '';
	epgDateRange().forEach(function(date) {
		var button = E('button', {
			'class': 'mr-epg-day' + (date === self.epgSelectedDate ? ' active' : ''),
			'type': 'button',
			'click': function() {
				if (self.epgSelectedDate === date)
					return;
				self.epgSelectedDate = date;
				self.renderEPGDays();
				self.loadEPG();
			}
		}, [ dateLabel(date) ]);
		days.appendChild(button);
	});
};

Player.prototype.setEPGMessage = function(message) {
	var list = this.el('epgList');
	list.textContent = '';
	list.appendChild(E('div', { 'class': 'mr-epg-empty' }, [ message ]));
};

Player.prototype.renderEPGPrograms = function(channel, guide, date) {
	var guideChannel = ((guide && guide.channels) || []).find(function(ch) {
		return (channel.id && ch.id === channel.id) || streamKey(getStreamFromURL(ch.url || '')) === this.currentChannelKey;
	}, this);
	var day = parseGuideDate(date);
	var programs = ((guideChannel && guideChannel.programs) || []).map(function(program) {
		return {
			title: program.title || '-',
			start: program.start,
			stop: program.stop,
			startTime: programTime(day, program.start),
			stopTime: programTime(day, program.stop)
		};
	}).filter(function(program) {
		return program.startTime;
	}).sort(function(a, b) {
		return a.startTime.getTime() - b.startTime.getTime();
	});

	if (!programs.length) {
		this.setEPGMessage(_('No guide data for this channel on selected day'));
		return;
	}

	var now = Date.now();
	var today = isTodayDate(date);
	var list = this.el('epgList');
	list.textContent = '';
	programs.forEach(function(program) {
		var item = E('div', { 'class': 'mr-epg-item' }, [
			E('div', { 'class': 'mr-epg-time' }, [ formatTime(program.start) + ' - ' + formatTime(program.stop) ]),
			E('div', { 'class': 'mr-epg-program-title' }, [ program.title ])
		]);
		if (today && program.startTime.getTime() <= now && (!program.stopTime || program.stopTime.getTime() > now))
			item.classList.add('current');
		if (today && program.stopTime && program.stopTime.getTime() < now)
			item.classList.add('past');
		list.appendChild(item);
	});
};

Player.prototype.loadEPG = function() {
	var self = this;
	var channel = this.currentChannel();
	this.renderEPGDays();
	if (!channel) {
		this.el('epgTitle').textContent = _('Program Guide');
		this.setEPGMessage(_('No channel selected'));
		return;
	}
	var date = this.epgSelectedDate || formatDate(new Date());
	this.epgSelectedDate = date;
	this.el('epgTitle').textContent = _('Program Guide') + ' - ' + (channel.name || channel.id || this.currentChannelKey);
	if (this.epgGuideCache[date]) {
		this.renderEPGPrograms(channel, this.epgGuideCache[date], date);
		return;
	}
	this.epgLoadingDate = date;
	this.setEPGMessage(_('Loading guide...'));
	callGuide(date).then(function(guide) {
		self.epgGuideCache[date] = guide || {};
		if (self.epgLoadingDate === date && self.epgSelectedDate === date)
			self.renderEPGPrograms(channel, self.epgGuideCache[date], date);
	}).catch(function(err) {
		console.warn(err);
		if (self.epgLoadingDate === date && self.epgSelectedDate === date)
			self.setEPGMessage(_('Guide unavailable'));
	});
};

Player.prototype.clearStallTimer = function() {
	if (this.stallTimer) {
		window.clearTimeout(this.stallTimer);
		this.stallTimer = null;
	}
};

Player.prototype.clearMSEErrorTimer = function() {
	if (this.mseErrorTimer) {
		window.clearTimeout(this.mseErrorTimer);
		this.mseErrorTimer = null;
	}
};

Player.prototype.scheduleFatalReconnect = function(stream, reason) {
	var self = this;
	if (!stream || this.retryTimer || this.isReconnecting || this.mseErrorTimer)
		return;
	if (this.selectedPlaybackMode() === 'auto' && this.activePlaybackMode !== 'hls' && !this.autoFallbackUsed) {
		this.autoFallbackUsed = true;
		this.el('status').textContent = reason + ', switching to HLS...';
		this.mseErrorTimer = window.setTimeout(function() {
			self.mseErrorTimer = null;
			self.reconnect(stream, reason, 'hls');
		}, this.fatalMSEReconnectMS);
		return;
	}
	this.el('status').textContent = reason + ', rebuilding player...';
	this.mseErrorTimer = window.setTimeout(function() {
		self.mseErrorTimer = null;
		self.reconnect(stream, reason);
	}, this.fatalMSEReconnectMS);
};

Player.prototype.tryResumePlayback = function(reason) {
	var video = this.el('video');
	var now = Date.now();
	if (!this.currentStream || !video.paused || this.isReconnecting)
		return;
	if (now - this.lastResumeAttemptAt < this.resumeAttemptMS)
		return;
	this.lastResumeAttemptAt = now;
	this.el('status').textContent = reason + ', trying to resume playback...';
	var playPromise = video.play();
	if (playPromise)
		playPromise.catch(function(err) { console.warn('resume playback failed:', err); });
};

Player.prototype.markPlaybackProgress = function() {
	var video = this.el('video');
	if (!video)
		return false;
	var progressed = false;
	if (video.currentTime !== this.lastPlaybackTime) {
		this.lastPlaybackTime = video.currentTime;
		progressed = true;
	}
	if (video.readyState >= HTMLMediaElement.HAVE_CURRENT_DATA && video.videoWidth > 0 && video.videoHeight > 0) {
		this.firstFrameSeen = true;
		progressed = true;
	}
	if (progressed) {
		this.lastPlaybackProgressAt = Date.now();
		this.clearStallTimer();
	}
	return progressed;
};

Player.prototype.msSincePlaybackProgress = function() {
	return Date.now() - this.lastPlaybackProgressAt;
};

Player.prototype.reconnectThreshold = function() {
	return this.firstFrameSeen ? this.playbackStallMS : this.startupGraceMS;
};

Player.prototype.standalonePlayerURL = function(stream) {
	return this.relayBaseURL + '/player?url=' + encodeURIComponent(streamKey(stream));
};

Player.prototype.playStream = function(stream, updateURL) {
	if (window.location.protocol == 'https:') {
		window.open(this.standalonePlayerURL(stream), 'multicast_relay_player', 'noopener');
		return;
	}
	this.retryCount = 0;
	this.autoFallbackUsed = false;
	this.activePlaybackMode = this.initialPlaybackMode();
	this.stop();
	if (updateURL !== false)
		this.updatePageURL(stream);
	this.connect(stream);
};

Player.prototype.playbackDiagnostics = function() {
	var video = this.el('video');
	var err = video.error;
	return {
		readyState: video.readyState,
		networkState: video.networkState,
		paused: video.paused,
		ended: video.ended,
		currentTime: video.currentTime,
		duration: video.duration,
		width: video.videoWidth,
		height: video.videoHeight,
		errorCode: err ? err.code : 0,
		errorMessage: err ? err.message : '',
		activePlaybackMode: this.activePlaybackMode,
		retryCount: this.retryCount,
		firstFrameSeen: this.firstFrameSeen,
		msSinceProgress: this.msSincePlaybackProgress(),
		msSinceConnect: this.lastConnectAt ? Date.now() - this.lastConnectAt : 0,
		isReconnecting: this.isReconnecting,
		stream: streamKey(this.currentStream)
	};
};

Player.prototype.reconnect = function(stream, reason, nextMode) {
	var self = this;
	var serial = this.playSerial;
	if (!stream || this.retryTimer || this.isReconnecting)
		return;
	console.warn('reconnect:', reason, this.playbackDiagnostics());
	if (nextMode)
		this.activePlaybackMode = nextMode;
	this.isReconnecting = true;
	this.stopForReconnect();
	this.retryCount++;
	var delay = Math.min(15000, 2000 * this.retryCount) + this.teardownGraceMS;
	this.el('status').textContent = reason + ', reconnecting in ' + Math.round(delay / 1000) + 's...';
	this.retryTimer = window.setTimeout(function() {
		self.retryTimer = null;
		self.isReconnecting = false;
		if (serial !== self.playSerial)
			return;
		self.connect(stream);
	}, delay);
};

Player.prototype.stop = function() {
	this.playSerial++;
	if (this.retryTimer) {
		window.clearTimeout(this.retryTimer);
		this.retryTimer = null;
	}
	this.isReconnecting = false;
	this.stopForReconnect();
};

Player.prototype.stopForReconnect = function() {
	var video = this.el('video');
	if (this.statsTimer) {
		window.clearInterval(this.statsTimer);
		this.statsTimer = null;
	}
	this.clearStallTimer();
	this.clearMSEErrorTimer();
	var oldHlsPlayer = this.hlsPlayer;
	this.hlsPlayer = null;
	if (oldHlsPlayer)
		oldHlsPlayer.destroy();
	var oldPlayer = this.player;
	this.player = null;
	if (oldPlayer) {
		try { oldPlayer.pause(); } catch (e) {}
		try { oldPlayer.unload(); } catch (e) {}
		try { oldPlayer.detachMediaElement(); } catch (e) {}
		oldPlayer.destroy();
	}
	video.pause();
	video.removeAttribute('src');
	video.srcObject = null;
	video.load();
	this.el('loading').style.display = 'block';
	this.el('stats').textContent = '';
};

Player.prototype.startStatsTimer = function() {
	var self = this;
	if (this.statsTimer)
		window.clearInterval(this.statsTimer);
	this.statsTimer = window.setInterval(function() { self.updateStats(); }, 500);
};

Player.prototype.connectHLS = function(stream, serial) {
	var self = this;
	var video = this.el('video');
	var url = this.hlsURL(stream);
	if (this.nativeHlsSupported()) {
		video.src = url;
		var nativePromise = video.play();
		if (nativePromise)
			nativePromise.catch(function(err) {
				if (serial !== self.playSerial)
					return;
				console.warn('hls playback start failed:', err, self.playbackDiagnostics());
				self.el('status').textContent = _('HLS playback failed: %s').format(err && err.message ? err.message : err);
			});
		this.startStatsTimer();
		return;
	}
	ensureHLS().then(function(Hls) {
		if (serial !== self.playSerial)
			return;
		if (!Hls.isSupported()) {
			if (self.selectedPlaybackMode() === 'auto') {
				self.reconnect(stream, 'HLS not supported', 'direct');
				return;
			}
			self.el('status').textContent = _('This browser does not support HLS playback');
			return;
		}
		self.hlsPlayer = new Hls({
			enableWorker: true,
			liveSyncDurationCount: 3,
			liveMaxLatencyDurationCount: 6
		});
		self.hlsPlayer.on(Hls.Events.ERROR, function(event, data) {
			if (serial !== self.playSerial)
				return;
			console.error('hls error:', data, self.playbackDiagnostics());
			if (data && data.fatal) {
				if (self.selectedPlaybackMode() === 'auto') {
					self.reconnect(stream, 'fatal HLS error', 'direct');
					return;
				}
				self.el('status').textContent = _('Fatal HLS error');
				return;
			}
			self.el('status').textContent = _('HLS warning, monitoring playback...');
		});
		self.hlsPlayer.loadSource(url);
		self.hlsPlayer.attachMedia(video);
		self.hlsPlayer.on(Hls.Events.MANIFEST_PARSED, function() {
			if (serial !== self.playSerial)
				return;
			var playPromise = video.play();
			if (playPromise)
				playPromise.catch(function(err) {
					if (serial !== self.playSerial)
						return;
					console.warn('hls playback start failed:', err, self.playbackDiagnostics());
					self.el('status').textContent = _('HLS playback failed: %s').format(err && err.message ? err.message : err);
				});
		});
		self.startStatsTimer();
	}).catch(function(err) {
		console.warn(err);
		self.el('status').textContent = err.message || _('hls.js failed to load');
	});
};

Player.prototype.connectMpegTS = function(stream, serial) {
	var self = this;
	var video = this.el('video');
	ensureMpegTS().then(function(mpegts) {
		if (serial !== self.playSerial)
			return;
		if (!mpegts.isSupported()) {
			self.el('status').textContent = _('This browser does not support mpegts.js playback');
			return;
		}
		self.player = mpegts.createPlayer({
			type: 'mpegts',
			isLive: true,
			url: self.playbackURL(stream)
		}, {
			enableWorker: true,
			liveBufferLatencyChasing: true,
			liveBufferLatencyMaxLatency: 2,
			liveBufferLatencyMinRemain: 0.3,
			stashInitialSize: 128 * 1024
		});
		self.player.on(mpegts.Events.ERROR, function(type, detail, info) {
			if (serial !== self.playSerial)
				return;
			console.error('mpegts error:', type, detail, info, self.playbackDiagnostics());
			var typeText = String(type || '');
			var detailText = String(detail || '');
			if (video.error || typeText.indexOf('Media') >= 0 || detailText.indexOf('MediaMSEError') >= 0) {
				self.scheduleFatalReconnect(stream, 'fatal media buffer error');
				return;
			}
			if (typeText.indexOf('Network') < 0) {
				self.el('status').textContent = 'Playback warning: ' + type + ' / ' + detail;
				return;
			}
			self.el('status').textContent = _('Network warning, monitoring playback...');
			if (self.msSincePlaybackProgress() > self.reconnectThreshold())
				self.reconnect(stream, 'mpegts network error: ' + detail);
		});
		self.player.on(mpegts.Events.LOADING_COMPLETE, function() {
			if (serial !== self.playSerial)
				return;
			self.el('status').textContent = _('Stream ended');
		});
		video.addEventListener('loadedmetadata', function() {
			self.el('status').textContent = _('Metadata loaded, waiting for video...');
		}, { once: true });
		video.addEventListener('playing', function() {
			self.retryCount = 0;
			self.el('loading').style.display = 'none';
			self.el('status').textContent = _('Playing %s').format(self.playbackLabel());
		}, { once: true });
		self.player.attachMediaElement(video);
		self.player.load();
		var playPromise = video.play();
		if (playPromise) {
			playPromise.catch(function(err) {
				if (serial !== self.playSerial)
					return;
				console.warn('playback start failed:', err, self.playbackDiagnostics());
				var errName = err && err.name ? err.name : '';
				if (errName === 'NotAllowedError') {
					video.controls = true;
					self.el('status').textContent = _('Click the video to start playback with audio');
					return;
				}
				self.reconnect(stream, 'playback source failed: ' + errName);
			});
		}
		self.startStatsTimer();
	}).catch(function(err) {
		console.warn(err);
		self.el('status').textContent = err.message || _('mpegts.js failed to load');
	});
};

Player.prototype.connect = function(stream) {
	var serial = this.playSerial;
	this.lastPlaybackTime = 0;
	this.lastPlaybackProgressAt = Date.now();
	this.lastConnectAt = Date.now();
	this.firstFrameSeen = false;
	this.isReconnecting = false;
	this.currentStream = stream;
	this.currentChannelKey = streamKey(stream);
	this.setActiveChannel();
	this.loadEPG();
	this.el('streamInfo').textContent = stream.proto.toUpperCase() + ' ' + stream.addr + ':' + stream.port;
	this.el('status').textContent = _('Connecting to %s...').format(this.playbackLabel());
	this.el('loading').style.display = 'block';
	if (this.usesHLS()) {
		this.connectHLS(stream, serial);
		return;
	}
	this.connectMpegTS(stream, serial);
};

Player.prototype.updateStats = function() {
	var video = this.el('video');
	if (!video)
		return;
	this.markPlaybackProgress();
	var size = video.videoWidth && video.videoHeight ? video.videoWidth + 'x' + video.videoHeight : 'no frame';
	var msSinceProgress = this.msSincePlaybackProgress();
	this.el('stats').textContent = size + ' / ' + video.currentTime.toFixed(1) + 's / idle ' + Math.round(msSinceProgress / 1000) + 's';
	if (video.videoWidth > 0 && video.videoHeight > 0 && video.currentTime > 0) {
		this.firstFrameSeen = true;
		this.el('loading').style.display = 'none';
	}
	if (this.currentStream && !this.usesHLS() && video.paused && !video.ended && msSinceProgress > this.resumeAttemptMS)
		this.tryResumePlayback('Playback paused');
	if (this.currentStream && !this.usesHLS() && video.paused && !video.ended && msSinceProgress > this.pausedReconnectMS)
		this.reconnect(this.currentStream, 'playback remained paused');
	else if (this.currentStream && msSinceProgress > this.reconnectThreshold())
		this.reconnect(this.currentStream, 'playback stopped progressing');
	else if (this.currentStream && !this.firstFrameSeen && Date.now() - this.lastConnectAt > 5000)
		this.el('status').textContent = _('Waiting for first frames...');
};

return view.extend({
	load: function() {
		return Promise.all([ callStats(), callChannels() ]);
	},

	render: function(data) {
		var root = E('div', {}, [ E('h2', [ _('IPTV Multicast Relay - Player') ]) ]);
		var player = new Player(root, data[0] || {}, data[1] || []);
		window.setTimeout(function() { player.render(); }, 0);
		return root;
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
