'use strict';
'require view';
'require form';

return view.extend({
	render: function() {
		var m, s, o;

		m = new form.Map('multicast-relay', _('IPTV Multicast Relay'), _('Configure the multicast-to-unicast relay service.'));
		s = m.section(form.NamedSection, 'main', 'multicast-relay', _('Service Settings'));
		s.addremove = false;
		s.anonymous = true;

		o = s.option(form.Flag, 'enabled', _('Enabled'));
		o.default = o.enabled;

		o = s.option(form.Value, 'http_listen', _('HTTP Listen Address'), _('Address and port for the HTTP server, e.g. 0.0.0.0:8088'));
		o.placeholder = '0.0.0.0:8088';

		o = s.option(form.Value, 'multicast_interface', _('Multicast Interface'), _('Interface used to join IPTV multicast groups, e.g. eth1 or br-iptv. Leave empty for system default.'));
		o.rmempty = true;

		o = s.option(form.Value, 'playlist_json', _('External Playlist JSON'), _('Path to a refreshed playlist.json file. When set, /playlist.m3u is generated from this file on each request.'));
		o.placeholder = '/etc/multicast-relay/playlist.json';

		o = s.option(form.Value, 'epg_dir', _('EPG Directory'), _('Directory containing refreshed *_epg.json files. /epg.xml is generated from these files.'));
		o.placeholder = '/etc/multicast-relay';

		o = s.option(form.Value, 'socket_buffer_size', _('Socket Buffer Size'), _('UDP socket receive buffer in bytes.'));
		o.datatype = 'uinteger';
		o.placeholder = '4194304';

		o = s.option(form.Value, 'max_clients', _('Max Clients'), _('Maximum total streaming clients. 0 means unlimited.'));
		o.datatype = 'uinteger';
		o.placeholder = '0';

		o = s.option(form.Value, 'max_clients_per_stream', _('Max Clients Per Stream'), _('Maximum WebSocket/HLS subscribers per stream. 0 means unlimited.'));
		o.datatype = 'uinteger';
		o.placeholder = '0';

		o = s.option(form.Value, 'ffmpeg_path', _('FFmpeg Path'), _('Path to ffmpeg used by the Jellyfin remux endpoint.'));
		o.placeholder = '/usr/bin/ffmpeg';

		o = s.option(form.Value, 'raw_flush_size', _('Raw Flush Size'), _('Bytes to accumulate before flushing raw TS to HTTP clients.'));
		o.datatype = 'uinteger';

		o = s.option(form.Value, 'raw_flush_interval_ms', _('Raw Flush Interval'), _('Maximum milliseconds to hold raw TS before flushing. 0 disables time-based flushing.'));
		o.datatype = 'uinteger';

		o = s.option(form.Flag, 'refresh_enabled', _('Enable Playlist/EPG Refresh'));
		o.default = o.enabled;

		o = s.option(form.Value, 'refresh_interval_hours', _('Refresh Interval Hours'), _('How often to run the external playlist and EPG refresh scripts.'));
		o.datatype = 'uinteger';
		o.placeholder = '24';

		o = s.option(form.Value, 'channels_script', _('Channels Script'), _('External script that writes playlist JSON to stdout.'));
		o.placeholder = '/usr/share/multicast-relay/getChannelsList.sh';

		o = s.option(form.Value, 'epg_script', _('EPG Script'), _('External script that accepts channelId as first argument and writes EPG JSON to stdout.'));
		o.placeholder = '/usr/share/multicast-relay/getPlaybillsByChannelId.sh';

		o = s.option(form.Flag, 'refresh_on_start', _('Refresh On Start'));
		o.default = o.disabled;

		return m.render();
	}
});
