'use strict';
'require view';
'require rpc';
'require ui';

var UI_VERSION = '2026-05-19-player-4';
var MPEGT_URL = 'https://cdn.jsdelivr.net/npm/mpegts.js@1.7.3/dist/mpegts.min.js';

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
	if (!logo || logo.charAt(0) != '/')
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

function ensureMpegTS() {
	if (window.mpegts)
		return Promise.resolve(window.mpegts);
	return new Promise(function(resolve, reject) {
		var script = document.createElement('script');
		script.src = MPEGT_URL;
		script.async = true;
		script.onload = function() {
			if (window.mpegts)
				resolve(window.mpegts);
			else
				reject(new Error('mpegts.js loaded but unavailable'));
		};
		script.onerror = function() { reject(new Error('failed to load mpegts.js')); };
		document.head.appendChild(script);
	});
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
		'.mr-epg-panel{height:132px;background:var(--mr-sidebar-bg);border-top:1px solid var(--mr-border);padding:10px 14px;flex-shrink:0;}' +
		'.mr-epg-title{color:var(--mr-accent);font-size:13px;font-weight:700;margin-bottom:8px;}' +
		'.mr-epg-timeline{display:flex;gap:8px;overflow-x:auto;padding-bottom:4px;}' +
		'.mr-epg-item{min-width:150px;max-width:190px;border:1px solid var(--mr-border);border-radius:6px;background:var(--mr-bg);padding:8px;font-size:12px;}' +
		'.mr-epg-item.past{opacity:.55;}' +
		'.mr-epg-item.current{border-color:var(--mr-accent);background:rgba(88,166,255,.16);}' +
		'.mr-epg-time{color:#8b949e;font-family:monospace;margin-bottom:5px;}' +
		'.mr-epg-program-title{overflow:hidden;text-overflow:ellipsis;white-space:nowrap;}' +
		'.mr-epg-empty{color:#8b949e;font-size:12px;padding:8px 0;}' +
		'@media (max-width:900px){.mr-player{height:auto;min-height:760px;flex-direction:column}.mr-player-sidebar{width:100%;max-height:42vh}.mr-channel-list{max-height:28vh}.mr-epg-panel{height:118px}}';
}

function Player(root, stats, channels) {
	this.root = root;
	this.stats = stats || {};
	this.relayBaseURL = relayBase(stats);
	this.channels = channels || [];
	this.currentStream = null;
	this.currentChannelKey = '';
	this.player = null;
	this.statsTimer = null;
	this.retryTimer = null;
	this.retryCount = 0;
	this.playSerial = 0;
	this.stallTimer = null;
	this.lastPlaybackTime = 0;
	this.lastPlaybackProgressAt = Date.now();
	this.lastConnectAt = 0;
	this.isReconnecting = false;
	this.firstFrameSeen = false;
	this.startupGraceMS = 20000;
	this.playbackStallMS = 18000;
	this.stallConfirmMS = 12000;
	this.teardownGraceMS = 400;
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
				E('div', { 'class': 'mr-epg-title' }, [ _('Program Guide') ]),
				E('div', { 'class': 'mr-epg-timeline' })
			])
		])
	]);
	this.root.appendChild(app);

	this.elements.video = app.querySelector('video');
	this.elements.loading = app.querySelector('.mr-loading');
	this.elements.status = app.querySelector('.mr-status');
	this.elements.streamInfo = app.querySelector('.mr-stream-info');
	this.elements.urlInput = app.querySelector('.mr-url-input');
	this.elements.stats = app.querySelector('.mr-stats');
	this.elements.categoryFilter = app.querySelector('.mr-filters select');
	this.elements.channelSearch = app.querySelector('.mr-filters input');
	this.elements.channelList = app.querySelector('.mr-channel-list');
	this.elements.epgTitle = app.querySelector('.mr-epg-title');
	this.elements.epgTimeline = app.querySelector('.mr-epg-timeline');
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
		if (self.msSincePlaybackProgress() > self.reconnectThreshold()) {
			self.reconnect(self.currentStream, 'video playback error');
			return;
		}
		self.el('status').textContent = _('Video warning, monitoring playback...');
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

Player.prototype.playbackURL = function(stream) {
	return this.directTSURL(stream);
};

Player.prototype.playbackLabel = function() {
	return 'direct MPEG-TS';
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

Player.prototype.setEPGMessage = function(message) {
	var timeline = this.el('epgTimeline');
	timeline.textContent = '';
	timeline.appendChild(E('div', { 'class': 'mr-epg-empty' }, [ message ]));
};

Player.prototype.renderEPGPrograms = function(channel, guides) {
	var self = this;
	var programs = [];
	(guides || []).forEach(function(guide) {
		var guideChannel = (guide.channels || []).find(function(ch) {
			return (channel.id && ch.id === channel.id) || streamKey(getStreamFromURL(ch.url || '')) === self.currentChannelKey;
		});
		if (!guideChannel || !guideChannel.programs)
			return;
		var day = parseGuideDate(guide.date || guide.start);
		programs = programs.concat(guideChannel.programs.map(function(program) {
			return {
				title: program.title || '-',
				start: program.start,
				stop: program.stop,
				startTime: programTime(day, program.start),
				stopTime: programTime(day, program.stop)
			};
		}));
	});
	if (!programs.length) {
		this.setEPGMessage(_('No guide data for this channel'));
		return;
	}
	var now = Date.now();
	var normalized = programs.filter(function(program) {
		return program.startTime;
	}).sort(function(a, b) {
		return a.startTime.getTime() - b.startTime.getTime();
	});
	var currentIndex = normalized.findIndex(function(program) {
		return program.startTime.getTime() <= now && (!program.stopTime || program.stopTime.getTime() > now);
	});
	if (currentIndex < 0) {
		currentIndex = normalized.findIndex(function(program) { return program.startTime.getTime() > now; });
		if (currentIndex < 0)
			currentIndex = normalized.length - 1;
	}
	var start = Math.max(0, currentIndex - 2);
	var end = Math.min(normalized.length, start + 10);
	start = Math.max(0, end - 10);
	var timeline = this.el('epgTimeline');
	timeline.textContent = '';
	normalized.slice(start, end).forEach(function(program, idx) {
		var actualIndex = start + idx;
		var item = E('div', { 'class': 'mr-epg-item' }, [
			E('div', { 'class': 'mr-epg-time' }, [ formatTime(program.start) + ' - ' + formatTime(program.stop) ]),
			E('div', { 'class': 'mr-epg-program-title' }, [ program.title ])
		]);
		if (actualIndex === currentIndex)
			item.classList.add('current');
		if (program.startTime.getTime() < now && actualIndex !== currentIndex)
			item.classList.add('past');
		timeline.appendChild(item);
	});
};

Player.prototype.loadEPG = function() {
	var self = this;
	var channel = this.currentChannel();
	if (!channel) {
		this.setEPGMessage(_('No channel selected'));
		return;
	}
	this.el('epgTitle').textContent = _('Program Guide') + ' - ' + (channel.name || channel.id || this.currentChannelKey);
	this.setEPGMessage(_('Loading guide...'));
	var today = new Date();
	var dates = [ formatDate(addDays(today, -1)), formatDate(today), formatDate(addDays(today, 1)) ];
	Promise.all(dates.map(function(date) { return callGuide(date); }))
		.then(function(guides) { self.renderEPGPrograms(channel, guides); })
		.catch(function(err) {
			console.warn(err);
			self.setEPGMessage(_('Guide unavailable'));
		});
};

Player.prototype.clearStallTimer = function() {
	if (this.stallTimer) {
		window.clearTimeout(this.stallTimer);
		this.stallTimer = null;
	}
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

Player.prototype.playStream = function(stream, updateURL) {
	this.retryCount = 0;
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
		retryCount: this.retryCount,
		firstFrameSeen: this.firstFrameSeen,
		msSinceProgress: this.msSincePlaybackProgress(),
		msSinceConnect: this.lastConnectAt ? Date.now() - this.lastConnectAt : 0,
		isReconnecting: this.isReconnecting,
		stream: streamKey(this.currentStream)
	};
};

Player.prototype.reconnect = function(stream, reason) {
	var self = this;
	var serial = this.playSerial;
	if (!stream || this.retryTimer || this.isReconnecting)
		return;
	console.warn('reconnect:', reason, this.playbackDiagnostics());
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

Player.prototype.connect = function(stream) {
	var self = this;
	var serial = this.playSerial;
	var video = this.el('video');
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
	this.el('status').textContent = _('Connecting to direct MPEG-TS...');
	this.el('loading').style.display = 'block';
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
			if (String(type).indexOf('Network') < 0) {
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
			self.el('status').textContent = _('Playing direct MPEG-TS');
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
		self.statsTimer = window.setInterval(function() { self.updateStats(); }, 500);
	}).catch(function(err) {
		console.warn(err);
		self.el('status').textContent = err.message || _('mpegts.js failed to load');
	});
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
	if (this.currentStream && msSinceProgress > this.reconnectThreshold())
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
