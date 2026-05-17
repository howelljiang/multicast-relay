module("luci.controller.multicast_relay", package.seeall)

function index()
    if not nixio.fs.access("/etc/config/multicast-relay") then
        return
    end

    entry({"admin", "services", "multicast_relay"}, firstchild(), _("IPTV Relay"), 45)
    entry({"admin", "services", "multicast_relay", "status"}, call("action_status"), _("Status"), 10)
    entry({"admin", "services", "multicast_relay", "settings"}, cbi("multicast_relay/settings"), _("Settings"), 20)
    entry({"admin", "services", "multicast_relay", "channels"}, cbi("multicast_relay/channels"), _("Channels"), 30)
end

function action_status()
    local api = require("luci.model.cbi.multicast_relay.channels")
    luci.template.render("multicast_relay/status", {})
end
