// HLS fallback using hls.js library
window.hlsInstance = null;

function loadHLSFallback(video, stream) {
  if (window.hlsInstance) {
    window.hlsInstance.destroy();
    window.hlsInstance = null;
  }

  const hlsURL = '/hls/' + stream.proto + '/' + stream.addr + ':' + stream.port + '/index.m3u8';
  const loadingEl = document.getElementById('loading');
  const statusEl = document.getElementById('status');

  if (typeof Hls !== 'undefined' && Hls.isSupported()) {
    window.hlsInstance = new Hls({
      lowLatencyMode: true,
      liveSyncDurationCount: 3,
      maxBufferLength: 30,
      maxMaxBufferLength: 60,
      enableWorker: true,
    });

    window.hlsInstance.loadSource(hlsURL);
    window.hlsInstance.attachMedia(video);

    window.hlsInstance.on(Hls.Events.MANIFEST_PARSED, function() {
      loadingEl.style.display = 'none';
      statusEl.textContent = 'Playing (HLS)';
      video.play().catch(function() {});
    });

    window.hlsInstance.on(Hls.Events.ERROR, function(event, data) {
      if (data.fatal) {
        switch (data.type) {
          case Hls.ErrorTypes.NETWORK_ERROR:
            statusEl.textContent = 'HLS network error, retrying...';
            window.hlsInstance.startLoad();
            break;
          case Hls.ErrorTypes.MEDIA_ERROR:
            statusEl.textContent = 'HLS media error, recovering...';
            window.hlsInstance.recoverMediaError();
            break;
          default:
            statusEl.textContent = 'HLS fatal error, cannot recover';
            window.hlsInstance.destroy();
            break;
        }
      }
    });
  } else if (video.canPlayType('application/vnd.apple.mpegurl')) {
    // Safari native HLS
    video.src = hlsURL;
    video.addEventListener('loadedmetadata', function() {
      loadingEl.style.display = 'none';
      statusEl.textContent = 'Playing (Native HLS)';
    });
    video.play().catch(function() {});
  } else {
    statusEl.textContent = 'HLS not supported in this browser';
  }
}
