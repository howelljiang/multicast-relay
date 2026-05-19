'use strict';
'require view';
'require form';
'require fs';
'require ui';
'require dom';
'require tools.widgets as widgets';

function cleanPath(path) {
	path = String(path || '/').replace(/\/+/g, '/');
	if (path.length > 1 && path.endsWith('/'))
		path = path.replace(/\/+$/, '');
	return path || '/';
}

function parentPath(path, root) {
	path = cleanPath(path);
	root = cleanPath(root);
	if (path == root || path == '/')
		return path;
	var idx = path.lastIndexOf('/');
	var parent = idx <= 0 ? '/' : path.slice(0, idx);
	return parent.indexOf(root) == 0 ? parent : root;
}

function joinPath(dir, name) {
	return cleanPath((dir == '/' ? '' : dir) + '/' + name);
}

var PathPicker = form.Value.extend({
	__name__: 'PathPicker',
	pathType: 'file',
	rootDirectory: '/',

	renderWidget: function(section_id, option_index, cfgvalue) {
		var value = cfgvalue != null ? cfgvalue : this.default;
		var input = E('input', {
			'id': this.cbid(section_id),
			'name': this.cbid(section_id),
			'type': 'text',
			'class': 'cbi-input-text',
			'value': value || '',
			'placeholder': this.placeholder || ''
		});
		var button = E('button', {
			'class': 'btn cbi-button-neutral',
			'click': this.openPicker.bind(this, input)
		}, [ this.pathType == 'directory' ? _('Browse directories') : _('Browse files') ]);
		return E('div', { 'style': 'display:flex; gap:6px; align-items:center;' }, [ input, button ]);
	},

	openPicker: function(input, ev) {
		ev.preventDefault();
		var root = cleanPath(this.rootDirectory || '/');
		var current = cleanPath(input.value || root);
		var selected = input.value || '';
		var list = E('div', { 'style': 'min-height:220px;' }, [ E('em', { 'class': 'spinning' }, _('Loading directory contents…')) ]);
		var pathLabel = E('code', [ current ]);
		var self = this;

		function load(path) {
			path = cleanPath(path);
			if (path.indexOf(root) != 0)
				path = root;
			current = path;
			dom.content(pathLabel, [ current ]);
			dom.content(list, [ E('em', { 'class': 'spinning' }, _('Loading directory contents…')) ]);
			return L.resolveDefault(fs.list(current), []).then(function(entries) {
				entries = (entries || []).filter(function(entry) {
					return entry.name && entry.name.charAt(0) != '.' && (self.pathType != 'directory' || entry.type == 'directory');
				}).sort(function(a, b) {
					if (a.type != b.type)
						return a.type == 'directory' ? -1 : 1;
					return L.naturalCompare(a.name, b.name);
				});

				var rows = [];
				if (current != root && current != '/')
					rows.push(E('tr', [
						E('td', { 'colspan': 3 }, [ E('button', { 'class': 'btn', 'click': function(e) { e.preventDefault(); load(parentPath(current, root)); } }, [ _('Up one level') ]) ])
					]));

				entries.forEach(function(entry) {
					var entryPath = joinPath(current, entry.name);
					var isDir = entry.type == 'directory';
					var openButton = isDir ? E('button', { 'class': 'btn', 'click': function(e) { e.preventDefault(); load(entryPath); } }, [ _('Open') ]) : '';
					var selectButton = (self.pathType == 'file' && !isDir) || (self.pathType == 'directory' && isDir)
						? E('button', { 'class': 'btn cbi-button-apply', 'click': function(e) { e.preventDefault(); selected = entryPath; input.value = selected; ui.hideModal(); } }, [ _('Select') ])
						: '';
					rows.push(E('tr', [
						E('td', [ isDir ? _('Directory') : _('File') ]),
						E('td', [ entry.name ]),
						E('td', { 'class': 'right' }, [ openButton, ' ', selectButton ])
					]));
				});

				if (!rows.length)
					rows.push(E('tr', [ E('td', { 'colspan': 3 }, [ E('em', [ _('No entries in this directory') ]) ]) ]));

				dom.content(list, [ E('table', { 'class': 'table' }, rows) ]);
			});
		}

		ui.showModal(this.title || _('Select path'), [
			E('p', [ _('Current directory: '), pathLabel ]),
			list,
			E('div', { 'class': 'right' }, [
				E('button', { 'class': 'btn', 'click': function(e) { e.preventDefault(); ui.hideModal(); } }, [ _('Cancel') ]),
				' ',
				E('button', { 'class': 'btn cbi-button-apply', 'click': function(e) { e.preventDefault(); if (self.pathType == 'directory') input.value = current; ui.hideModal(); } }, [ self.pathType == 'directory' ? _('Use current directory') : _('OK') ])
			])
		]);
		load(current);
	}
});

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

		o = s.option(widgets.DeviceSelect, 'multicast_interface', _('Multicast Interface'), _('Interface used to join IPTV multicast groups. Leave empty for system default.'));
		o.rmempty = true;
		o.noaliases = true;

		o = s.option(PathPicker, 'playlist_json', _('External Playlist JSON'), _('Path to a refreshed playlist.json file. When set, /playlist.m3u is generated from this file on each request.'));
		o.pathType = 'file';
		o.rootDirectory = '/etc/multicast-relay';
		o.default = '/etc/multicast-relay/playlist.json';
		o.rmempty = false;
		o.placeholder = '/etc/multicast-relay/playlist.json';

		o = s.option(PathPicker, 'epg_dir', _('EPG Directory'), _('Directory containing refreshed *_epg.json files. /epg.xml is generated from these files.'));
		o.pathType = 'directory';
		o.rootDirectory = '/etc/multicast-relay';
		o.default = '/etc/multicast-relay';
		o.rmempty = false;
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

		o = s.option(form.Value, 'ffmpeg_worker_url', _('FFmpeg Worker URL'), _('Docker FFmpeg worker base URL. When set, /ffmpeg and /transcode are proxied to this service instead of using OpenWrt ffmpeg.'));
		o.datatype = 'url';
		o.rmempty = true;
		o.placeholder = 'http://docker-host:8090';

		o = s.option(form.Value, 'ffmpeg_input_base_url', _('FFmpeg Input Base URL'), _('Base URL the worker uses to pull /ts streams from this router. Leave empty to use the current relay URL.'));
		o.datatype = 'url';
		o.rmempty = true;
		o.placeholder = 'http://router:8088';

		o = s.option(form.Flag, 'ffmpeg_fallback_direct', _('Fallback To Direct Stream'), _('Redirect /ffmpeg and /transcode to /ts when the worker is not configured or unavailable.'));
		o.default = o.enabled;

		o = s.option(form.Value, 'raw_flush_size', _('Raw Flush Size'), _('Bytes to accumulate before flushing raw TS to HTTP clients.'));
		o.datatype = 'uinteger';

		o = s.option(form.Value, 'raw_flush_interval_ms', _('Raw Flush Interval'), _('Maximum milliseconds to hold raw TS before flushing. 0 disables time-based flushing.'));
		o.datatype = 'uinteger';

		o = s.option(form.Flag, 'refresh_enabled', _('Enable Playlist/EPG Refresh'));
		o.default = o.enabled;

		o = s.option(form.Value, 'refresh_interval_hours', _('Refresh Interval Hours'), _('How often to run the external playlist and EPG refresh scripts.'));
		o.datatype = 'uinteger';
		o.placeholder = '24';

		o = s.option(PathPicker, 'channels_script', _('Channels Script'), _('External script that writes playlist JSON to stdout.'));
		o.pathType = 'file';
		o.rootDirectory = '/usr/share/multicast-relay';
		o.default = '/usr/share/multicast-relay/getChannelsList.sh';
		o.rmempty = false;
		o.placeholder = '/usr/share/multicast-relay/getChannelsList.sh';

		o = s.option(PathPicker, 'epg_script', _('EPG Script'), _('External script that accepts channelId as first argument and writes EPG JSON to stdout.'));
		o.pathType = 'file';
		o.rootDirectory = '/usr/share/multicast-relay';
		o.default = '/usr/share/multicast-relay/getPlaybillsByChannelId.sh';
		o.rmempty = false;
		o.placeholder = '/usr/share/multicast-relay/getPlaybillsByChannelId.sh';

		o = s.option(form.Flag, 'refresh_on_start', _('Refresh On Start'));
		o.default = o.disabled;

		o = s.option(form.Flag, 'sniff_enabled', _('Enable HTTP Sniffing'), _('Listen on the IPTV LAN interface and collect cleartext HTTP candidates.'));
		o.default = o.disabled;

		o = s.option(widgets.DeviceSelect, 'sniff_interface', _('Sniff Interface'), _('Interface to monitor for IPTV HTTP traffic.'));
		o.rmempty = true;
		o.noaliases = true;

		o = s.option(PathPicker, 'sniff_output_dir', _('Sniff Output Directory'), _('Persistent directory for confirmed candidates and templates.'));
		o.pathType = 'directory';
		o.rootDirectory = '/etc/multicast-relay';
		o.placeholder = '/etc/multicast-relay/sniff';

		o = s.option(PathPicker, 'sniff_sample_dir', _('Sniff Sample Directory'), _('Temporary directory for captured request/response samples.'));
		o.pathType = 'directory';
		o.rootDirectory = '/tmp/multicast-relay';
		o.placeholder = '/tmp/multicast-relay/sniff/samples';

		o = s.option(form.Value, 'sniff_max_body_bytes', _('Sniff Max Body Bytes'), _('Maximum bytes saved from each HTTP body.'));
		o.datatype = 'uinteger';
		o.placeholder = '1048576';

		o = s.option(form.Value, 'sniff_retention_hours', _('Sniff Retention Hours'), _('How long temporary sniff samples should be retained.'));
		o.datatype = 'uinteger';
		o.placeholder = '24';

		return m.render();
	}
});
