// Raw MPEG-TS player using mpegts.js
(function() {
'use strict';

const video = document.getElementById('video');
const loading = document.getElementById('loading');
const statusEl = document.getElementById('status');
const streamInfo = document.getElementById('stream-info');
const urlInput = document.getElementById('url-input');
const statsEl = document.getElementById('stats');
const categoryFilter = document.getElementById('category-filter');
const channelSearch = document.getElementById('channel-search');
const playbackMode = document.getElementById('playback-mode');
const epgTitle = document.getElementById('epg-title');
const epgTimeline = document.getElementById('epg-timeline');

let currentStream = null;
let currentChannelKey = '';
let channels = [];
let player = null;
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
  if (currentStream || !channels.length) return;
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

function setEPGMessage(message) {
  epgTimeline.textContent = '';
  const item = document.createElement('div');
  item.className = 'epg-empty';
  item.textContent = message;
  epgTimeline.appendChild(item);
}

function renderEPGPrograms(channel, guides) {
  let programs = [];
  (guides || []).forEach(function(guide) {
    const guideChannel = (guide.channels || []).find(function(ch) {
      return (channel.id && ch.id === channel.id) || streamKey(getStreamFromURL(ch.url || '')) === currentChannelKey;
    });
    if (!guideChannel || !guideChannel.programs) return;
    const day = parseGuideDate(guide.date || guide.start);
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
    setEPGMessage('No guide data for this channel');
    return;
  }

  const now = Date.now();
  const normalized = programs.filter(function(program) {
    return program.startTime;
  }).sort(function(a, b) {
    return a.startTime.getTime() - b.startTime.getTime();
  });

  let currentIndex = normalized.findIndex(function(program) {
    return program.startTime.getTime() <= now && (!program.stopTime || program.stopTime.getTime() > now);
  });
  if (currentIndex < 0) {
    currentIndex = normalized.findIndex(function(program) {
      return program.startTime.getTime() > now;
    });
    if (currentIndex < 0) currentIndex = normalized.length - 1;
  }

  let start = Math.max(0, currentIndex - 2);
  let end = Math.min(normalized.length, start + 10);
  start = Math.max(0, end - 10);
  epgTimeline.textContent = '';
  normalized.slice(start, end).forEach(function(program, idx) {
    const actualIndex = start + idx;
    const item = document.createElement('div');
    item.className = 'epg-item';
    if (actualIndex === currentIndex) item.classList.add('current');
    if (program.startTime.getTime() < now && actualIndex !== currentIndex) item.classList.add('past');

    const time = document.createElement('div');
    time.className = 'epg-time';
    time.textContent = formatTime(program.start) + ' - ' + formatTime(program.stop);
    item.appendChild(time);

    const title = document.createElement('div');
    title.className = 'epg-program-title';
    title.textContent = program.title;
    item.appendChild(title);
    epgTimeline.appendChild(item);
  });
}

function loadEPG() {
  const channel = currentChannel();
  if (!channel) {
    setEPGMessage('No channel selected');
    return;
  }
  epgTitle.textContent = 'Program Guide - ' + (channel.name || channel.id || currentChannelKey);
  setEPGMessage('Loading guide...');
  const today = new Date();
  const dates = [ formatDate(addDays(today, -1)), formatDate(today), formatDate(addDays(today, 1)) ];
  Promise.all(dates.map(function(date) {
    return fetch('/api/guide?date=' + encodeURIComponent(date)).then(function(res) {
      if (!res.ok) throw new Error('load guide failed');
      return res.json();
    });
  }))
    .then(function(guides) { renderEPGPrograms(channel, guides); })
    .catch(function(err) {
      console.warn(err);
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
    text.textContent = ch.name || ch.id || item.dataset.streamKey;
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

function directTSURL(stream) {
  return window.location.origin + '/ts/' + stream.proto + '/' + stream.addr + ':' + stream.port;
}

function playbackURL(stream) {
  return directTSURL(stream);
}

function playbackLabel() {
  return 'direct MPEG-TS';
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
  activePlaybackMode = 'direct';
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
    retryCount: retryCount,
    firstFrameSeen: firstFrameSeen,
    msSinceProgress: msSincePlaybackProgress(),
    msSinceConnect: lastConnectAt ? Date.now() - lastConnectAt : 0,
    msSinceResumeAttempt: lastResumeAttemptAt ? Date.now() - lastResumeAttemptAt : 0,
    isReconnecting: isReconnecting,
    stream: streamKey(currentStream)
  };
}

function reconnect(stream, reason) {
  const serial = playSerial;
  if (!stream || retryTimer || isReconnecting) return;
  console.warn('reconnect:', reason, playbackDiagnostics());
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
  if (retryTimer) {
    clearTimeout(retryTimer);
    retryTimer = null;
  }
  isReconnecting = false;
  stopForReconnect();
}

function stopForReconnect() {
  if (statsTimer) {
    clearInterval(statsTimer);
    statsTimer = null;
  }
  clearStallTimer();
  clearMSEErrorTimer();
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
        statusEl.textContent = 'Click the video to start playback with audio';
        return;
      }
      if (errName === 'AbortError') {
        statusEl.textContent = 'Playback start interrupted, monitoring...';
        return;
      }
      if (errName === 'NotSupportedError') {
        statusEl.textContent = 'Playback source is not supported by this browser';
        return;
      }
      statusEl.textContent = 'Playback start warning: ' + errName;
    });
  }

  statsTimer = setInterval(updateStats, 500);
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
  const size = video.videoWidth && video.videoHeight ? video.videoWidth + 'x' + video.videoHeight : 'no frame';
  const msSinceProgress = msSincePlaybackProgress();
  statsEl.textContent = size + ' / ' + video.currentTime.toFixed(1) + 's / idle ' + Math.round(msSinceProgress / 1000) + 's';
  if (video.videoWidth > 0 && video.videoHeight > 0 && video.currentTime > 0) {
    firstFrameSeen = true;
    loading.style.display = 'none';
  }
  if (currentStream && video.paused && !video.ended && msSinceProgress > resumeAttemptMS) {
    tryResumePlayback('Playback paused');
  }
  if (currentStream && video.paused && !video.ended && msSinceProgress > pausedReconnectMS) {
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
  const stream = getStreamFromURL(url) || streamFromRelayURL(url);
  if (!stream) {
    statusEl.textContent = 'Invalid stream URL format';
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

(function() {
  loadChannels();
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
