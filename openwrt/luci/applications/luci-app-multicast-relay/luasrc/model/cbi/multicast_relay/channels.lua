-- Channel mappings form
m = Map("multicast-relay", translate("Channel Mappings"),
    translate("Optional friendly name mappings for M3U playlist generation. Streams also work without configuration via /udp/<addr>:<port> URLs."))

s = m:section(TypedSection, "channel", translate("Channels"))
s.addremove = true
s.anonymous = true

s:option(Value, "name", translate("Channel Name"))
s:option(Value, "url", translate("Stream URL"),
    translate("Format: udp://<multicast_ip>:<port> or rtp://<multicast_ip>:<port>"))
s:option(Value, "logo", translate("Logo URL"),
    translate("Optional channel logo URL"))

return m
