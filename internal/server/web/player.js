// Raw MPEG-TS player using mpegts.js
(function() {
'use strict';

const video = document.getElementById('video');
const loading = document.getElementById('loading');
const statusEl = document.getElementById('status');
const streamInfo = document.getElementById('stream-info');
const urlInput = document.getElementById('url-input');
const statsEl = document.getElementById('stats');
const mediaInfoButton = document.getElementById('btn-media-info');
const mediaInfoPanel = document.getElementById('media-info-panel');
const categoryFilter = document.getElementById('category-filter');
const channelSearch = document.getElementById('channel-search');
const playbackMode = document.getElementById('playback-mode');
const epgTitle = document.getElementById('epg-title');
const epgDays = document.getElementById('epg-days');
const epgList = document.getElementById('epg-list');

let currentStream = null;
let isPlayingReplay = false;
let currentChannelKey = '';
let channels = [];
let ffmpegProfiles = [];
let epgSelectedDate = formatDate(new Date());
let epgGuideCache = {};
let epgLoadingDate = '';
let player = null;
let hlsPlayer = null;
let statsTimer = null;
let retryTimer = null;
let retryCount = 0;
let playSerial = 0;
let activePlaybackMode = 'direct';
let autoFallbackUsed = false;
let stallTimer = null;
let lastPlaybackTime = 0;
let lastPlaybackProgressAt = Date.now();
let lastConnectAt = 0;
let isReconnecting = false;
let firstFrameSeen = false;
let lastResumeAttemptAt = 0;
let mseErrorTimer = null;
let mediaInfoVisible = false;
let playbackFrameSamples = [];
let lastDecodedFrames = 0;
let lastFrameSampleAt = 0;
const startupGraceMS = 20000;
const playbackStallMS = 18000;
const stallConfirmMS = 12000;
const pausedReconnectMS = 8000;
const resumeAttemptMS = 3000;
const fatalMSEReconnectMS = 1000;
const teardownGraceMS = 400;

function iconURL(logo) {
  if (!logo || logo.charAt(0) !== '/') return logo;
  return window.location.origin + logo;
}

function getStreamFromURL(url) {
  const match = url.match(/^(udp|rtp):\/\/([\d.]+):(\d+)/);
  if (!match) return null;
  return { proto: match[1], addr: match[2], port: match[3] };
}

function getChannelIDFromPageURL() {
  const match = window.location.pathname.match(/^\/channel\/([^/]+)/);
  return match ? decodeURIComponent(match[1]) : '';
}

function getStreamFromPageURL() {
  const path = window.location.pathname;
  const match = path.match(/^\/(udp|rtp)\/([\d.]+):(\d+)/);
  if (!match) return null;
  return { proto: match[1], addr: match[2], port: match[3] };
}

function streamKey(stream) {
  return stream ? stream.proto + '://' + stream.addr + ':' + stream.port : '';
}

function relayPath(stream) {
  return '/' + stream.proto + '/' + stream.addr + ':' + stream.port;
}

function relayPathForChannel(channel, stream) {
  return channel && channel.id ? '/channel/' + encodeURIComponent(channel.id) : relayPath(stream);
}

function updatePageURL(stream) {
  const path = relayPathForChannel(currentChannel(), stream);
  if (window.location.pathname !== path) {
    window.history.pushState(null, '', path);
  }
}

function resolveChannelID(id) {
  for (let i = 0; i < channels.length; i++) {
    if (channels[i].id !== id) continue;
    const stream = getStreamFromURL(channels[i].url || '');
    if (!stream) return null;
    return { channel: channels[i], stream: stream };
  }
  return null;
}

function streamFromRelayURL(url) {
  const u = new URL(url, window.location.origin);
  const channelMatch = u.pathname.match(/^\/channel\/([^/]+)/);
  if (channelMatch) {
    const resolved = resolveChannelID(decodeURIComponent(channelMatch[1]));
    return resolved && resolved.stream;
  }
  const match = u.pathname.match(/^\/(udp|rtp)\/([\d.]+):(\d+)/);
  if (!match) return null;
  return { proto: match[1], addr: match[2], port: match[3] };
}

function setActiveChannel() {
  document.querySelectorAll('#channel-list li').forEach(function(item) {
    item.classList.toggle('active', item.dataset.streamKey === currentChannelKey);
  });
}

function playFirstChannel() {
  if (currentStream || isPlayingReplay || !channels.length) return;
  if (new URLSearchParams(window.location.search).get('replay')) return;
  const pageChannelID = getChannelIDFromPageURL();
  if (pageChannelID) {
    const resolved = resolveChannelID(pageChannelID);
    if (resolved) {
      urlInput.value = '/channel/' + encodeURIComponent(resolved.channel.id);
      playStream(resolved.stream, false);
      return;
    }
  }
  for (let i = 0; i < channels.length; i++) {
    const stream = getStreamFromURL(channels[i].url || '');
    if (!stream) continue;
    urlInput.value = channels[i].id ? '/channel/' + encodeURIComponent(channels[i].id) : channels[i].url || '';
    playStream(stream, true);
    return;
  }
}

function formatDate(date) {
  return date.getFullYear() + '-' + String(date.getMonth() + 1).padStart(2, '0') + '-' + String(date.getDate()).padStart(2, '0');
}

function addDays(date, days) {
  const result = new Date(date.getFullYear(), date.getMonth(), date.getDate(), 0, 0, 0, 0);
  result.setDate(result.getDate() + days);
  return result;
}

function formatTime(value) {
  if (!value) return '--:--';
  return String(value).slice(0, 5);
}

function programTime(date, value) {
  const parts = String(value || '').split(':');
  if (parts.length < 2) return null;
  const h = Number(parts[0]);
  const m = Number(parts[1]);
  if (Number.isNaN(h) || Number.isNaN(m)) return null;
  return new Date(date.getFullYear(), date.getMonth(), date.getDate(), h, m, 0, 0);
}

function parseGuideDate(value) {
  const parts = String(value || '').split('-');
  if (parts.length !== 3) return new Date();
  return new Date(Number(parts[0]), Number(parts[1]) - 1, Number(parts[2]), 0, 0, 0, 0);
}

function currentChannel() {
  for (let i = 0; i < channels.length; i++) {
    const stream = getStreamFromURL(channels[i].url || '');
    if (streamKey(stream) === currentChannelKey) return channels[i];
  }
  return null;
}

function epgDateRange() {
  const today = new Date();
  const dates = [];
  for (let offset = -3; offset <= 3; offset++) dates.push(formatDate(addDays(today, offset)));
  return dates;
}

function isTodayDate(date) {
  return date === formatDate(new Date());
}

function dateLabel(date) {
  const today = new Date();
  const value = parseGuideDate(date);
  const diff = Math.round((value.getTime() - new Date(today.getFullYear(), today.getMonth(), today.getDate()).getTime()) / 86400000);
  if (diff === -1) return 'Yesterday';
  if (diff === 0) return 'Today';
  if (diff === 1) return 'Tomorrow';
  return ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'][value.getDay()] + ' ' + String(value.getMonth() + 1).padStart(2, '0') + '/' + String(value.getDate()).padStart(2, '0');
}

function renderEPGDays() {
  epgDays.textContent = '';
  epgDateRange().forEach(function(date) {
    const button = document.createElement('button');
    button.className = 'epg-day';
    if (date === epgSelectedDate) button.classList.add('active');
    button.type = 'button';
    button.textContent = dateLabel(date);
    button.addEventListener('click', function() {
      if (epgSelectedDate === date) return;
      epgSelectedDate = date;
      renderEPGDays();
      loadEPG();
    });
    epgDays.appendChild(button);
  });
}

function setEPGMessage(message) {
  epgList.textContent = '';
  const item = document.createElement('div');
  item.className = 'epg-empty';
  item.textContent = message;
  epgList.appendChild(item);
}

function renderEPGPrograms(channel, guide, date) {
  const guideChannel = ((guide && guide.channels) || []).find(function(ch) {
    return (channel.id && ch.id === channel.id) || streamKey(getStreamFromURL(ch.url || '')) === currentChannelKey;
  });
  const day = parseGuideDate(date);
  const programs = ((guideChannel && guideChannel.programs) || []).map(function(program) {
    return {
      title: program.title || '-',
      start: program.start,
      stop: program.stop,
      startCompact: program.startCompact || '',
      stopCompact: program.stopCompact || '',
      canReplay: !!program.canReplay,
      startTime: programTime(day, program.start),
      stopTime: programTime(day, program.stop)
    };
  }).filter(function(program) {
    return program.startTime;
  }).sort(function(a, b) {
    return a.startTime.getTime() - b.startTime.getTime();
  });

  if (!programs.length) {
    setEPGMessage('No guide data for this channel on selected day');
    return;
  }

  const now = Date.now();
  const today = isTodayDate(date);
  epgList.textContent = '';
  programs.forEach(function(program) {
    const item = document.createElement('div');
    item.className = 'epg-item';
    if (today && program.startTime.getTime() <= now && (!program.stopTime || program.stopTime.getTime() > now)) item.classList.add('current');
    if (today && program.stopTime && program.stopTime.getTime() < now) item.classList.add('past');

    const time = document.createElement('div');
    time.className = 'epg-time';
    time.textContent = formatTime(program.start) + ' - ' + formatTime(program.stop);
    item.appendChild(time);

    const title = document.createElement('div');
    title.className = 'epg-program-title';
    title.textContent = program.title;
    item.appendChild(title);

    if (program.canReplay && channel.id && program.startCompact && program.stopCompact) {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.textContent = '回放';
      btn.style.cssText = 'margin-left:auto;padding:2px 8px;font-size:12px;cursor:pointer;border:1px solid #37c;background:#37c;color:#fff;border-radius:4px;';
      btn.addEventListener('click', function() {
        const replayURL = '/replay/' + encodeURIComponent(channel.id) + '/index.m3u8?start=' + encodeURIComponent(program.startCompact) + '&end=' + encodeURIComponent(program.stopCompact);
        playReplayURL(replayURL, (channel.name || channel.id) + ' - ' + program.title);
      });
      item.appendChild(btn);
    }
    epgList.appendChild(item);
  });
}

function playReplayURL(url, label) {
  stop();
  isPlayingReplay = true;
  const serial = playSerial;
  currentStream = null;
  lastPlaybackTime = 0;
  lastPlaybackProgressAt = Date.now();
  lastConnectAt = Date.now();
  firstFrameSeen = false;
  streamInfo.textContent = '回放 ' + (label || url);
  statusEl.textContent = '正在加载回放…';
  loading.style.display = 'block';
  urlInput.value = url;

  if (nativeHlsSupported()) {
    video.src = url;
    video.play().catch(function() {});
    startStatsTimer();
    return;
  }
  if (typeof Hls !== 'undefined' && Hls.isSupported()) {
    const hls = new Hls({ enableWorker: true, lowLatencyMode: false });
    hlsPlayer = hls;
    hls.on(Hls.Events.MANIFEST_PARSED, function() {
      if (serial !== playSerial) return;
      loading.style.display = 'none';
      statusEl.textContent = '正在回放：' + (label || url);
      video.play().catch(function() {});
    });
    hls.on(Hls.Events.ERROR, function(event, data) {
      if (serial !== playSerial) return;
      if (data && data.fatal) {
        loading.style.display = 'none';
        statusEl.textContent = '回放失败：' + (data.details || data.type);
      }
    });
    hls.loadSource(url);
    hls.attachMedia(video);
    startStatsTimer();
    return;
  }
  statusEl.textContent = 'HLS replay unsupported in this browser; copy URL to VLC: ' + window.location.origin + url;
}

function loadEPG() {
  const channel = currentChannel();
  renderEPGDays();
  if (!channel) {
    epgTitle.textContent = 'Program Guide';
    setEPGMessage('No channel selected');
    return;
  }
  const date = epgSelectedDate || formatDate(new Date());
  epgSelectedDate = date;
  epgTitle.textContent = 'Program Guide - ' + (channel.name || channel.id || currentChannelKey);
  if (epgGuideCache[date]) {
    renderEPGPrograms(channel, epgGuideCache[date], date);
    return;
  }
  epgLoadingDate = date;
  setEPGMessage('Loading guide...');
  fetch('/api/guide?date=' + encodeURIComponent(date)).then(function(res) {
    if (!res.ok) throw new Error('load guide failed');
    return res.json();
  }).then(function(guide) {
    epgGuideCache[date] = guide || {};
    if (epgLoadingDate === date && epgSelectedDate === date)
      renderEPGPrograms(channel, epgGuideCache[date], date);
  }).catch(function(err) {
    console.warn(err);
    if (epgLoadingDate === date && epgSelectedDate === date)
      setEPGMessage('Guide unavailable');
  });
}

function channelMatchesFilters(ch) {
  const selectedCategory = categoryFilter.value;
  const query = channelSearch.value.trim().toLowerCase();
  if (selectedCategory && String(ch.category || '').split(' / ').indexOf(selectedCategory) < 0) return false;
  if (query) {
    const haystack = [ ch.name, ch.id, ch.category ].join(' ').toLowerCase();
    if (haystack.indexOf(query) < 0) return false;
  }
  return true;
}

function updateCategoryFilter() {
  const previous = categoryFilter.value;
  const categories = [];
  const seen = {};
  channels.forEach(function(ch) {
    String(ch.category || '').split(' / ').forEach(function(category) {
      category = category.trim();
      if (!category || seen[category]) return;
      seen[category] = true;
      categories.push(category);
    });
  });
  categories.sort();
  categoryFilter.textContent = '';
  categoryFilter.appendChild(new Option('All categories', ''));
  categories.forEach(function(category) {
    categoryFilter.appendChild(new Option(category, category));
  });
  categoryFilter.value = seen[previous] ? previous : '';
}

function channelCodecSummary(channel) {
  if (!channel) return '';
  const codec = channel.codec || {};
  const videoCodec = codec.videoCodec || (codec.hasVideo ? 'video' : '');
  const audioCodec = codec.audioCodec || (codec.hasAudio ? 'audio' : '');
  if (videoCodec || audioCodec) return [videoCodec, audioCodec].filter(Boolean).join(' / ');
  if (channel.scanStatus === 'pending') return 'scanning codec...';
  if (channel.scanStatus === 'timeout') return 'codec scan timeout';
  if (channel.scanStatus === 'error') return 'codec scan error';
  return 'codec unknown';
}

function renderChannelList() {
  const list = document.getElementById('channel-list');
  list.textContent = '';
  const filtered = channels.filter(channelMatchesFilters);
  if (!filtered.length) {
    const empty = document.createElement('li');
    empty.className = 'empty';
    empty.textContent = channels.length ? 'No matching channels' : 'No channels';
    list.appendChild(empty);
    return;
  }

  filtered.forEach(function(ch) {
    const stream = getStreamFromURL(ch.url || '');
    if (!stream) return;
    const item = document.createElement('li');
    item.dataset.streamKey = streamKey(stream);
    item.title = ch.url || '';

    if (ch.logo) {
      const img = document.createElement('img');
      img.src = iconURL(ch.logo);
      img.alt = '';
      item.appendChild(img);
    }

    const text = document.createElement('span');
    text.className = 'channel-text';

    const name = document.createElement('span');
    name.className = 'channel-name';
    name.textContent = ch.name || ch.id || item.dataset.streamKey;
    text.appendChild(name);

    const codec = document.createElement('span');
    codec.className = 'channel-codec';
    codec.textContent = channelCodecSummary(ch);
    text.appendChild(codec);

    item.appendChild(text);

    item.addEventListener('click', function() {
      urlInput.value = ch.id ? '/channel/' + encodeURIComponent(ch.id) : ch.url || '';
      playStream(stream, true);
    });
    list.appendChild(item);
  });
  setActiveChannel();
}

function renderChannels(loadedChannels) {
  channels = loadedChannels || [];
  updateCategoryFilter();
  renderChannelList();
  playFirstChannel();
}

function loadChannels() {
  fetch('/api/channels')
    .then(function(res) {
      if (!res.ok) throw new Error('load channels failed');
      return res.json();
    })
    .then(renderChannels)
    .catch(function(err) {
      console.warn(err);
      renderChannels([]);
    });
}

function loadProfiles() {
  return fetch('/api/ffmpeg/profiles')
    .then(function(res) {
      if (!res.ok) throw new Error('load profiles failed');
      return res.json();
    })
    .then(function(profiles) {
      ffmpegProfiles = profiles || [];
      renderProfileModes();
    })
    .catch(function(err) {
      console.warn(err);
      ffmpegProfiles = [];
      renderProfileModes();
    });
}

function renderProfileModes() {
  if (!playbackMode) return;
  const existing = {};
  Array.prototype.forEach.call(playbackMode.options, function(option) {
    existing[option.value] = true;
  });
  ffmpegProfiles.forEach(function(profile) {
    if (!profile || !profile.name || existing['profile:' + profile.name]) return;
    const option = new Option(profile.label || profile.name, 'profile:' + profile.name);
    option.title = profile.description || '';
    playbackMode.appendChild(option);
    existing[option.value] = true;
  });
}

function directTSURL(stream) {
  return window.location.origin + '/ts/' + stream.proto + '/' + stream.addr + ':' + stream.port;
}

function hlsURL(stream) {
  return profileURL(stream, 'hls-h264-1080p-mpegts');
}

function fmp4URL(stream) {
  return profileURL(stream, 'hls-remux-fmp4');
}

function profileURL(stream, name) {
  return window.location.origin + '/' + encodeURIComponent(name) + '/' + stream.proto + '/' + stream.addr + ':' + stream.port + '/index.m3u8';
}

function hasProfile(name) {
  return ffmpegProfiles.some(function(profile) {
    return profile && profile.enabled !== false && profile.name === name;
  });
}

function firstAvailableProfile(names) {
  for (let i = 0; i < names.length; i++) {
    if (hasProfile(names[i])) return names[i];
  }
  return '';
}

function mediaSourceTypeSupported(type) {
  return typeof MediaSource !== 'undefined' && typeof MediaSource.isTypeSupported === 'function' && MediaSource.isTypeSupported(type);
}

function supportsH264AAC() {
  return !!(video.canPlayType('video/mp4; codecs="avc1.640028, mp4a.40.2"') || mediaSourceTypeSupported('video/mp4; codecs="avc1.640028, mp4a.40.2"'));
}

function supportsHEVC() {
  return !!(video.canPlayType('video/mp4; codecs="hev1.1.6.L120.90, mp4a.40.2"') || video.canPlayType('video/mp4; codecs="hvc1.1.6.L120.90, mp4a.40.2"') || mediaSourceTypeSupported('video/mp4; codecs="hev1.1.6.L120.90, mp4a.40.2"') || mediaSourceTypeSupported('video/mp4; codecs="hvc1.1.6.L120.90, mp4a.40.2"'));
}

function autoProfileName() {
  const channel = currentChannel();
  const codec = (channel && channel.codec) || {};
  const recommended = (channel && channel.recommendedProfile) || '';
  const compatProfile = firstAvailableProfile(['hls-h264-1080p-mpegts']);

  if (recommended === 'hls-hevc-4k-fmp4' && !supportsHEVC()) return compatProfile;
  if (recommended && hasProfile(recommended)) return recommended;

  if (codec.videoCodec === 'h264' && codec.audioCodec === 'aac') {
    return firstAvailableProfile(['hls-h264-1080p-mpegts']);
  }
  if (codec.videoCodec === 'hevc') {
    if (supportsHEVC()) return firstAvailableProfile(['hls-hevc-4k-fmp4', 'hls-remux-fmp4', 'hls-h264-1080p-mpegts']);
    return compatProfile;
  }
  return compatProfile;
}

function remuxURL(stream) {
  return window.location.origin + '/ffmpeg/' + stream.proto + '/' + stream.addr + ':' + stream.port;
}

function transcodeURL(stream) {
  return window.location.origin + '/transcode/' + stream.proto + '/' + stream.addr + ':' + stream.port;
}

function nativeHlsSupported() {
  return video.canPlayType('application/vnd.apple.mpegurl') || video.canPlayType('application/x-mpegURL');
}

function selectedPlaybackMode() {
  return playbackMode ? playbackMode.value : 'auto';
}

function playbackURL(stream) {
  if (activePlaybackMode.indexOf('profile:') === 0) return profileURL(stream, activePlaybackMode.slice(8));
  if (activePlaybackMode === 'hls') return hlsURL(stream);
  if (activePlaybackMode === 'fmp4') return fmp4URL(stream);
  if (activePlaybackMode === 'remux') return remuxURL(stream);
  if (activePlaybackMode === 'transcode') return transcodeURL(stream);
  return directTSURL(stream);
}

function playbackLabel() {
  if (activePlaybackMode.indexOf('profile:') === 0) {
    const name = activePlaybackMode.slice(8);
    const profile = ffmpegProfiles.find(function(item) { return item.name === name; });
    return (profile && (profile.label || profile.name)) || name;
  }
  if (activePlaybackMode === 'hls') return 'compatible HLS';
  if (activePlaybackMode === 'fmp4') return 'fMP4 HLS';
  if (activePlaybackMode === 'remux') return 'remuxed MPEG-TS';
  if (activePlaybackMode === 'transcode') return 'transcoded MPEG-TS';
  return 'direct MPEG-TS';
}

function activeProfile() {
  if (activePlaybackMode.indexOf('profile:') !== 0) return null;
  const name = activePlaybackMode.slice(8);
  for (let i = 0; i < ffmpegProfiles.length; i++) {
    if (ffmpegProfiles[i].name === name) return ffmpegProfiles[i];
  }
  return { name: name };
}

function inferredMediaFormat() {
  const profile = activeProfile();
  const name = profile && profile.name || activePlaybackMode;
  if (name.indexOf('av1') >= 0) return 'AV1 / AAC';
  if (name.indexOf('hevc') >= 0 || name.indexOf('h265') >= 0) return 'HEVC / AAC';
  if (name.indexOf('h264') >= 0 || name === 'hls' || name === 'transcode') return 'H.264 / AAC';
  if (name.indexOf('remux') >= 0 || name === 'fmp4' || name === 'remux') return 'Source codec / remux';
  if (name === 'direct') return 'Source MPEG-TS';
  return 'Unknown';
}

function hlsLevelInfo() {
  if (!hlsPlayer || !hlsPlayer.levels || hlsPlayer.currentLevel < 0) return null;
  return hlsPlayer.levels[hlsPlayer.currentLevel] || null;
}

function sampleFrameRate() {
  if (!video || typeof video.getVideoPlaybackQuality !== 'function') return;
  const quality = video.getVideoPlaybackQuality();
  const now = performance.now();
  const decoded = quality.totalVideoFrames || 0;
  if (lastFrameSampleAt && now > lastFrameSampleAt && decoded >= lastDecodedFrames) {
    const fps = (decoded - lastDecodedFrames) * 1000 / (now - lastFrameSampleAt);
    if (Number.isFinite(fps) && fps >= 0) {
      playbackFrameSamples.push(fps);
      if (playbackFrameSamples.length > 6) playbackFrameSamples.shift();
    }
  }
  lastFrameSampleAt = now;
  lastDecodedFrames = decoded;
}

function averageFrameRate() {
  if (!playbackFrameSamples.length) return '';
  const sum = playbackFrameSamples.reduce(function(total, value) { return total + value; }, 0);
  return (sum / playbackFrameSamples.length).toFixed(1) + ' fps';
}

function mediaInfoRows() {
  const quality = video && typeof video.getVideoPlaybackQuality === 'function' ? video.getVideoPlaybackQuality() : null;
  const level = hlsLevelInfo();
  const profile = activeProfile();
  return [
    ['Mode', playbackLabel()],
    ['Profile', profile && profile.name || activePlaybackMode],
    ['Format', inferredMediaFormat()],
    ['Resolution', video.videoWidth && video.videoHeight ? video.videoWidth + 'x' + video.videoHeight : 'no frame'],
    ['Frame rate', averageFrameRate() || (level && level.attrs && level.attrs['FRAME-RATE'] ? level.attrs['FRAME-RATE'] + ' fps' : 'unknown')],
    ['Current time', video.currentTime.toFixed(1) + 's'],
    ['Ready state', String(video.readyState)],
    ['Network state', String(video.networkState)],
    ['Decoded frames', quality ? String(quality.totalVideoFrames || 0) : 'unavailable'],
    ['Dropped frames', quality ? String(quality.droppedVideoFrames || 0) : 'unavailable'],
    ['HLS level', level ? [level.width && level.height ? level.width + 'x' + level.height : '', level.codecSet || '', level.bitrate ? Math.round(level.bitrate / 1000) + ' kbps' : ''].filter(Boolean).join(' / ') : 'n/a'],
    ['URL', currentStream ? playbackURL(currentStream) : 'none']
  ];
}

function updateMediaInfo() {
  if (!mediaInfoPanel || !mediaInfoVisible) return;
  const rows = mediaInfoRows();
  mediaInfoPanel.textContent = '';
  const title = document.createElement('div');
  title.className = 'media-info-title';
  title.textContent = 'Media Info';
  mediaInfoPanel.appendChild(title);
  rows.forEach(function(row) {
    const item = document.createElement('div');
    item.className = 'media-info-row';
    const key = document.createElement('span');
    key.className = 'media-info-key';
    key.textContent = row[0];
    const value = document.createElement('span');
    value.className = 'media-info-value';
    value.textContent = row[1];
    item.appendChild(key);
    item.appendChild(value);
    mediaInfoPanel.appendChild(item);
  });
}

function setMediaInfoVisible(visible) {
  mediaInfoVisible = visible;
  if (!mediaInfoPanel || !mediaInfoButton) return;
  mediaInfoPanel.hidden = !visible;
  mediaInfoButton.classList.toggle('active', visible);
  mediaInfoButton.setAttribute('aria-expanded', visible ? 'true' : 'false');
  updateMediaInfo();
}

function resetFrameRateSamples() {
  playbackFrameSamples = [];
  lastDecodedFrames = 0;
  lastFrameSampleAt = 0;
}

function initialPlaybackMode() {
  const mode = selectedPlaybackMode();
  if (mode.indexOf('profile:') === 0) return mode;
  if (mode === 'direct' || mode === 'remux' || mode === 'transcode' || mode === 'fmp4' || mode === 'hls') return mode;
  const profile = autoProfileName();
  if (profile) return profile === 'hls' ? 'hls' : 'profile:' + profile;
  return 'hls';
}

function usesHLS() {
  return activePlaybackMode === 'hls' || activePlaybackMode === 'fmp4' || activePlaybackMode.indexOf('profile:') === 0;
}

function clearStallTimer() {
  if (stallTimer) {
    clearTimeout(stallTimer);
    stallTimer = null;
  }
}

function clearMSEErrorTimer() {
  if (mseErrorTimer) {
    clearTimeout(mseErrorTimer);
    mseErrorTimer = null;
  }
}

function scheduleFatalReconnect(stream, reason) {
  if (!stream || retryTimer || isReconnecting || mseErrorTimer) return;
  const mode = selectedPlaybackMode();
  if (mode === 'auto' && activePlaybackMode !== 'hls' && !autoFallbackUsed) {
    autoFallbackUsed = true;
    statusEl.textContent = reason + ', switching to HLS...';
    mseErrorTimer = setTimeout(function() {
      mseErrorTimer = null;
      reconnect(stream, reason, 'hls');
    }, fatalMSEReconnectMS);
    return;
  }
  statusEl.textContent = reason + ', rebuilding player...';
  mseErrorTimer = setTimeout(function() {
    mseErrorTimer = null;
    reconnect(stream, reason);
  }, fatalMSEReconnectMS);
}

function markPlaybackProgress() {
  if (!video) return false;
  let progressed = false;
  if (video.currentTime !== lastPlaybackTime) {
    lastPlaybackTime = video.currentTime;
    progressed = true;
  }
  if (video.readyState >= HTMLMediaElement.HAVE_CURRENT_DATA && video.videoWidth > 0 && video.videoHeight > 0) {
    firstFrameSeen = true;
    progressed = true;
  }
  if (progressed) {
    lastPlaybackProgressAt = Date.now();
    clearStallTimer();
  }
  return progressed;
}

function msSincePlaybackProgress() {
  return Date.now() - lastPlaybackProgressAt;
}

function reconnectThreshold() {
  return firstFrameSeen ? playbackStallMS : startupGraceMS;
}

function tryResumePlayback(reason) {
  if (!currentStream || !video.paused || isReconnecting) return;
  const now = Date.now();
  if (now - lastResumeAttemptAt < resumeAttemptMS) return;
  lastResumeAttemptAt = now;
  statusEl.textContent = reason + ', trying to resume playback...';
  const playPromise = video.play();
  if (playPromise) {
    playPromise.catch(function(err) {
      console.warn('resume playback failed:', err, playbackDiagnostics());
    });
  }
}

function playStream(stream, updateURL) {
  retryCount = 0;
  autoFallbackUsed = false;
  activePlaybackMode = initialPlaybackMode();
  stop();
  if (updateURL !== false) updatePageURL(stream);
  connect(stream);
}

function playbackDiagnostics() {
  const err = video.error;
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
    activePlaybackMode: activePlaybackMode,
    retryCount: retryCount,
    firstFrameSeen: firstFrameSeen,
    msSinceProgress: msSincePlaybackProgress(),
    msSinceConnect: lastConnectAt ? Date.now() - lastConnectAt : 0,
    msSinceResumeAttempt: lastResumeAttemptAt ? Date.now() - lastResumeAttemptAt : 0,
    isReconnecting: isReconnecting,
    stream: streamKey(currentStream)
  };
}

function reconnect(stream, reason, nextMode) {
  const serial = playSerial;
  if (!stream || retryTimer || isReconnecting) return;
  console.warn('reconnect:', reason, playbackDiagnostics());
  if (nextMode) activePlaybackMode = nextMode;
  isReconnecting = true;
  stopForReconnect();
  retryCount++;
  const delay = Math.min(15000, 2000 * retryCount) + teardownGraceMS;
  statusEl.textContent = reason + ', reconnecting in ' + Math.round(delay / 1000) + 's...';
  retryTimer = setTimeout(function() {
    retryTimer = null;
    isReconnecting = false;
    if (serial !== playSerial) return;
    connect(stream);
  }, delay);
}

function stop() {
  playSerial++;
  resetFrameRateSamples();
  if (retryTimer) {
    clearTimeout(retryTimer);
    retryTimer = null;
  }
  isReconnecting = false;
  isPlayingReplay = false;
  stopForReconnect();
}

function stopForReconnect() {
  if (statsTimer) {
    clearInterval(statsTimer);
    statsTimer = null;
  }
  clearStallTimer();
  clearMSEErrorTimer();
  const oldHlsPlayer = hlsPlayer;
  hlsPlayer = null;
  if (oldHlsPlayer) {
    oldHlsPlayer.destroy();
  }
  const oldPlayer = player;
  player = null;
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
  loading.style.display = 'block';
  statsEl.textContent = '';
}

function startStatsTimer() {
  if (statsTimer) clearInterval(statsTimer);
  statsTimer = setInterval(updateStats, 500);
}

function connectHLS(stream, serial) {
  const url = playbackURL(stream);
  if (nativeHlsSupported()) {
    video.src = url;
    const playPromise = video.play();
    if (playPromise) {
      playPromise.catch(function(err) {
        if (serial !== playSerial) return;
        console.warn('hls playback start failed:', err, playbackDiagnostics());
        statusEl.textContent = 'HLS playback failed: ' + (err && err.message ? err.message : err);
      });
    }
    startStatsTimer();
    return;
  }
  if (typeof Hls === 'undefined' || !Hls.isSupported()) {
    if (selectedPlaybackMode() === 'auto') {
      reconnect(stream, 'HLS not supported', 'direct');
      return;
    }
    statusEl.textContent = 'This browser does not support HLS playback';
    return;
  }
  hlsPlayer = new Hls({
    enableWorker: true,
    liveSyncDurationCount: 1,
    liveMaxLatencyDurationCount: 3,
    manifestLoadingMaxRetry: 0,
    levelLoadingMaxRetry: 1,
    fragLoadingMaxRetry: 1,
  });
  hlsPlayer.on(Hls.Events.ERROR, function(event, data) {
    if (serial !== playSerial) return;
    console.error('hls error:', data, playbackDiagnostics());
    if (data && data.fatal) {
      if (selectedPlaybackMode() === 'auto') {
        reconnect(stream, 'fatal HLS error', 'direct');
        return;
      }
      statusEl.textContent = 'Fatal HLS error';
      return;
    }
    statusEl.textContent = 'HLS warning, monitoring playback...';
  });
  hlsPlayer.loadSource(url);
  hlsPlayer.attachMedia(video);
  hlsPlayer.on(Hls.Events.MANIFEST_PARSED, function() {
    if (serial !== playSerial) return;
    const playPromise = video.play();
    if (playPromise) {
      playPromise.catch(function(err) {
        if (serial !== playSerial) return;
        console.warn('hls playback start failed:', err, playbackDiagnostics());
        statusEl.textContent = 'HLS playback failed: ' + (err && err.message ? err.message : err);
      });
    }
  });
  startStatsTimer();
}

function connectMpegTS(stream, serial) {
  if (typeof mpegts === 'undefined') {
    statusEl.textContent = 'mpegts.js failed to load';
    return;
  }
  if (!mpegts.isSupported()) {
    statusEl.textContent = 'This browser does not support mpegts.js playback';
    return;
  }

  player = mpegts.createPlayer({
    type: 'mpegts',
    isLive: true,
    url: playbackURL(stream),
  }, {
    enableWorker: true,
    liveBufferLatencyChasing: true,
    liveBufferLatencyMaxLatency: 2,
    liveBufferLatencyMinRemain: 0.3,
    stashInitialSize: 128 * 1024,
  });

  player.on(mpegts.Events.ERROR, function(type, detail, info) {
    if (serial !== playSerial) return;
    console.error('mpegts error:', type, detail, info, playbackDiagnostics());
    const typeText = String(type || '');
    const detailText = String(detail || '');
    if (video.error || typeText.indexOf('Media') >= 0 || detailText.indexOf('MediaMSEError') >= 0) {
      scheduleFatalReconnect(stream, 'fatal media buffer error');
      return;
    }
    if (typeText.indexOf('Network') < 0) {
      statusEl.textContent = 'Playback warning: ' + type + ' / ' + detail;
      return;
    }
    statusEl.textContent = 'Network warning, monitoring playback...';
    if (msSincePlaybackProgress() > reconnectThreshold()) {
      reconnect(stream, 'mpegts network error: ' + detail);
    }
  });

  player.on(mpegts.Events.LOADING_COMPLETE, function() {
    if (serial !== playSerial) return;
    statusEl.textContent = 'Stream ended';
  });

  video.addEventListener('loadedmetadata', onLoadedMetadata, { once: true });
  video.addEventListener('playing', onPlaying, { once: true });

  player.attachMediaElement(video);
  player.load();
  const playPromise = video.play();
  if (playPromise) {
    playPromise.catch(function(err) {
      if (serial !== playSerial) return;
      console.warn('playback start failed:', err, playbackDiagnostics());
      const errName = err && err.name ? err.name : '';
      if (errName === 'NotAllowedError') {
        video.controls = true;
        statusEl.textContent = 'Click the video to start playback';
      } else {
        statusEl.textContent = 'Playback start failed: ' + (err && err.message ? err.message : err);
      }
    });
  }
  startStatsTimer();
}

function connect(stream) {
  const serial = playSerial;
  lastPlaybackTime = 0;
  lastPlaybackProgressAt = Date.now();
  lastConnectAt = Date.now();
  firstFrameSeen = false;
  isReconnecting = false;
  currentStream = stream;
  currentChannelKey = streamKey(stream);
  setActiveChannel();
  loadEPG();
  streamInfo.textContent = stream.proto.toUpperCase() + ' ' + stream.addr + ':' + stream.port;
  statusEl.textContent = 'Connecting to ' + playbackLabel() + '...';
  loading.style.display = 'block';

  if (usesHLS()) {
    connectHLS(stream, serial);
    return;
  }
  connectMpegTS(stream, serial);
}

function onLoadedMetadata() {
  statusEl.textContent = 'Metadata loaded, waiting for video...';
}

function onPlaying() {
  retryCount = 0;
  loading.style.display = 'none';
  statusEl.textContent = 'Playing ' + playbackLabel();
}

function updateStats() {
  if (!video) return;
  markPlaybackProgress();
  sampleFrameRate();
  const size = video.videoWidth && video.videoHeight ? video.videoWidth + 'x' + video.videoHeight : 'no frame';
  const msSinceProgress = msSincePlaybackProgress();
  statsEl.textContent = size + ' / ' + video.currentTime.toFixed(1) + 's / idle ' + Math.round(msSinceProgress / 1000) + 's';
  updateMediaInfo();
  if (video.videoWidth > 0 && video.videoHeight > 0 && video.currentTime > 0) {
    firstFrameSeen = true;
    loading.style.display = 'none';
  }
  if (currentStream && !usesHLS() && video.paused && !video.ended && msSinceProgress > resumeAttemptMS) {
    tryResumePlayback('Playback paused');
  }
  if (currentStream && !usesHLS() && video.paused && !video.ended && msSinceProgress > pausedReconnectMS) {
    reconnect(currentStream, 'playback remained paused');
  } else if (currentStream && msSinceProgress > reconnectThreshold()) {
    reconnect(currentStream, 'playback stopped progressing');
  } else if (currentStream && !firstFrameSeen && Date.now() - lastConnectAt > 5000) {
    statusEl.textContent = 'Waiting for first frames...';
  }
}

video.addEventListener('error', function() {
  console.error('video error:', playbackDiagnostics());
  if (!currentStream) return;
  scheduleFatalReconnect(currentStream, 'video media error');
});

video.addEventListener('stalled', function() {
  if (!currentStream || stallTimer) return;
  statusEl.textContent = 'Stream stalled, monitoring playback...';
  stallTimer = setTimeout(function() {
    stallTimer = null;
    if (currentStream && msSincePlaybackProgress() > stallConfirmMS) {
      reconnect(currentStream, 'stream stalled');
    }
  }, stallConfirmMS);
});

video.addEventListener('timeupdate', markPlaybackProgress);
video.addEventListener('playing', markPlaybackProgress);
video.addEventListener('canplay', markPlaybackProgress);
video.addEventListener('loadeddata', markPlaybackProgress);
video.addEventListener('progress', markPlaybackProgress);

video.addEventListener('click', function() {
  const playPromise = video.play();
  if (playPromise) {
    playPromise.catch(function(err) {
      console.warn('manual play failed:', err);
    });
  }
});

document.getElementById('btn-play-url').addEventListener('click', function() {
  const url = urlInput.value.trim();
  if (!url) return;
  if (url.indexOf('/replay/') === 0 || url.indexOf('/catchup/') === 0) {
    playReplayURL(url, url);
    return;
  }
  const stream = getStreamFromURL(url) || streamFromRelayURL(url);
  if (!stream) {
    statusEl.textContent = '无效的播放地址格式';
    return;
  }
  playStream(stream, true);
});

urlInput.addEventListener('keydown', function(e) {
  if (e.key === 'Enter') {
    document.getElementById('btn-play-url').click();
  }
});

categoryFilter.addEventListener('change', renderChannelList);
channelSearch.addEventListener('input', renderChannelList);
  if (playbackMode) {
    playbackMode.addEventListener('change', function() {
      if (currentStream) playStream(currentStream, false);
    });
  }

if (mediaInfoButton) {
  mediaInfoButton.addEventListener('click', function() {
    setMediaInfoVisible(!mediaInfoVisible);
  });
}

(function() {
  loadProfiles();
  loadChannels();
  const params = new URLSearchParams(window.location.search);
  const replayParam = params.get('replay');
  if (replayParam) {
    playReplayURL(replayParam, params.get('title') || 'Replay');
    return;
  }
  const pageChannelID = getChannelIDFromPageURL();
  if (!pageChannelID) {
    const autoStream = getStreamFromPageURL();
    if (autoStream) {
      urlInput.value = autoStream.proto + '://' + autoStream.addr + ':' + autoStream.port;
      playStream(autoStream, false);
    }
  }
})();

})();
