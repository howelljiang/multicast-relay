-- Server settings form
m = Map("multicast-relay", translate("IPTV Multicast Relay"),
    translate("Configure the multicast-to-unicast relay service."))

s = m:section(NamedSection, "main", "multicast-relay", translate("Service Settings"))

s:option(Flag, "enabled", translate("Enabled"))
s:option(Value, "http_listen", translate("HTTP Listen Address"),
    translate("Address and port for the HTTP server, e.g. 0.0.0.0:8088"))
s:option(Value, "multicast_interface", translate("Multicast Interface"),
    translate("Interface used to join IPTV multicast groups, e.g. eth1 or br-iptv. Leave empty for system default."))
s:option(Value, "playlist_json", translate("External Playlist JSON"),
    translate("Path to a refreshed playlist.json file. When set, /playlist.m3u is generated from this file on each request."))
s:option(Value, "epg_dir", translate("EPG Directory"),
    translate("Directory containing refreshed *_epg.json files. /epg.xml is generated from these files."))
s:option(Value, "socket_buffer_size", translate("Socket Buffer Size"),
    translate("UDP socket receive buffer in bytes (default 4194304 = 4MB)"))
s:option(Value, "max_clients", translate("Max Clients"),
    translate("Maximum total streaming clients. 0 means unlimited."))
s:option(Value, "max_clients_per_stream", translate("Max Clients Per Stream"),
    translate("Maximum WebSocket/HLS subscribers per stream. 0 means unlimited."))
s:option(Value, "ffmpeg_path", translate("FFmpeg Path"),
    translate("Path to ffmpeg used by the Jellyfin remux endpoint."))
s:option(Value, "raw_flush_size", translate("Raw Flush Size"),
    translate("Bytes to accumulate before flushing raw TS to HTTP clients."))
s:option(Value, "raw_flush_interval_ms", translate("Raw Flush Interval"),
    translate("Maximum milliseconds to hold raw TS before flushing. 0 disables time-based flushing."))
s:option(Flag, "refresh_enabled", translate("Enable Playlist/EPG Refresh"))
s:option(Value, "refresh_interval_hours", translate("Refresh Interval Hours"),
    translate("How often to run the external playlist and EPG refresh scripts."))
s:option(Value, "channels_script", translate("Channels Script"),
    translate("External script that writes playlist JSON to stdout."))
s:option(Value, "epg_script", translate("EPG Script"),
    translate("External script that accepts channelId as first argument and writes EPG JSON to stdout."))
s:option(Flag, "refresh_on_start", translate("Refresh On Start"))

return m
