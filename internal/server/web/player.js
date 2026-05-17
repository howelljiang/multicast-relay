// Raw MPEG-TS player using mpegts.js
(function() {
'use strict';

const video = document.getElementById('video');
const loading = document.getElementById('loading');
const statusEl = document.getElementById('status');
const streamInfo = document.getElementById('stream-info');
const urlInput = document.getElementById('url-input');
const statsEl = document.getElementById('stats');

let currentStream = null;
let player = null;
let statsTimer = null;

function getStreamFromURL(url) {
  const match = url.match(/^(udp|rtp):\/\/([\d.]+):(\d+)/);
  if (!match) return null;
  return { proto: match[1], addr: match[2], port: match[3] };
}

function getStreamFromPageURL() {
  const path = window.location.pathname;
  const match = path.match(/^\/(udp|rtp)\/([\d.]+):(\d+)/);
  if (!match) return null;
  return { proto: match[1], addr: match[2], port: match[3] };
}

function tsURL(stream) {
  return window.location.origin + '/ts/' + stream.proto + '/' + stream.addr + ':' + stream.port;
}

function stop() {
  if (statsTimer) {
    clearInterval(statsTimer);
    statsTimer = null;
  }
  if (player) {
    player.destroy();
    player = null;
  }
  video.removeAttribute('src');
  video.load();
  loading.style.display = 'block';
  statsEl.textContent = '';
}

function connect(stream) {
  currentStream = stream;
  streamInfo.textContent = stream.proto.toUpperCase() + ' ' + stream.addr + ':' + stream.port;
  statusEl.textContent = 'Connecting to raw MPEG-TS stream...';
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
    url: tsURL(stream),
  }, {
    enableWorker: true,
    liveBufferLatencyChasing: true,
    liveBufferLatencyMaxLatency: 2,
    liveBufferLatencyMinRemain: 0.3,
    stashInitialSize: 128 * 1024,
  });

  player.on(mpegts.Events.ERROR, function(type, detail, info) {
    console.error('mpegts error:', type, detail, info);
    statusEl.textContent = 'mpegts error: ' + type + ' / ' + detail;
  });

  player.on(mpegts.Events.LOADING_COMPLETE, function() {
    statusEl.textContent = 'Stream ended';
  });

  video.addEventListener('loadedmetadata', onLoadedMetadata, { once: true });
  video.addEventListener('playing', onPlaying, { once: true });

  player.attachMediaElement(video);
  player.load();
  const playPromise = video.play();
  if (playPromise) {
    playPromise.catch(function(err) {
      console.warn('autoplay blocked:', err);
      statusEl.textContent = 'Click the video to start playback';
    });
  }

  statsTimer = setInterval(updateStats, 500);
}

function onLoadedMetadata() {
  statusEl.textContent = 'Metadata loaded, waiting for video...';
}

function onPlaying() {
  loading.style.display = 'none';
  statusEl.textContent = 'Playing raw MPEG-TS';
}

function updateStats() {
  if (!video) return;
  const size = video.videoWidth && video.videoHeight ? video.videoWidth + 'x' + video.videoHeight : 'no frame';
  statsEl.textContent = size + ' / ' + video.currentTime.toFixed(1) + 's';
  if (video.videoWidth > 0 && video.videoHeight > 0 && video.currentTime > 0) {
    loading.style.display = 'none';
  }
}

video.addEventListener('click', function() {
  video.play();
});

document.getElementById('btn-play-url').addEventListener('click', function() {
  const url = urlInput.value.trim();
  if (!url) return;
  const stream = getStreamFromURL(url);
  if (!stream) {
    statusEl.textContent = 'Invalid stream URL format';
    return;
  }
  stop();
  connect(stream);
});

urlInput.addEventListener('keydown', function(e) {
  if (e.key === 'Enter') {
    document.getElementById('btn-play-url').click();
  }
});

(function() {
  const autoStream = getStreamFromPageURL();
  if (autoStream) {
    urlInput.value = autoStream.proto + '://' + autoStream.addr + ':' + autoStream.port;
    connect(autoStream);
  }
})();

})();
