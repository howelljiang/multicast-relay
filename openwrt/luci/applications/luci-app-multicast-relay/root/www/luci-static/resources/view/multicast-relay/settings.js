'use strict';
'require view';
'require form';
'require tools.widgets as widgets';

return view.extend({
	render: function() {
		var m, s, o;

		m = new form.Map(
			'multicast-relay',
			'IPTV 组播中继 - 设置',
			'只需配置好“基本设置”中的 IPTV 上游接口与官方机顶盒接口即可使用；其余页面保持默认即可满足绝大多数场景。'
		);

		s = m.section(form.NamedSection, 'main', 'multicast-relay');
		s.addremove = false;
		s.anonymous = true;

		s.tab('basic', '基本设置');
		s.tab('epg', '节目单与回放');
		s.tab('sniff', '抓包与密钥');
		s.tab('advanced', '转码与高级');

		// --- Tab 1: 基本设置 ---
		o = s.taboption('basic', form.Flag, 'enabled', '启用服务');
		o.default = o.enabled;

		o = s.taboption('basic', form.Value, 'http_listen', 'HTTP 监听地址', '供 Jellyfin / VLC 访问的端口，默认 0.0.0.0:8088。');
		o.placeholder = '0.0.0.0:8088';

		o = s.taboption('basic', widgets.DeviceSelect, 'multicast_interface', 'IPTV 组播上游接口', '连接运营商 IPTV 专网的 WAN 接口（例如 pppoe-itv_wan），同时作为 IGMP 代理上游。');
		o.rmempty = true;
		o.noaliases = true;

		o = s.taboption('basic', form.Flag, 'igmp_proxy_enabled', '启用官方机顶盒共存（内置 IGMP 代理）', '开启后官方机顶盒可正常直播，无需安装外部 igmpproxy。');
		o.default = o.enabled;

		o = s.taboption('basic', widgets.DeviceSelect, 'igmp_downstream_interface', '官方机顶盒接口 / 网桥', '连接官方 IPTV 机顶盒的专用网桥或网口（例如 br_itv）。');
		o.depends('igmp_proxy_enabled', '1');
		o.rmempty = true;
		o.noaliases = true;

		// --- Tab 2: 节目单与回放 ---
		o = s.taboption('epg', form.Value, 'active_provider', '运营商插件（Provider）', '位于 /etc/multicast-relay/providers/ 下的目录名，默认 default。');
		o.placeholder = 'default';
		o.default = 'default';

		o = s.taboption('epg', form.Flag, 'refresh_enabled', '自动定时刷新频道与节目单');
		o.default = o.enabled;

		o = s.taboption('epg', form.Value, 'refresh_interval_hours', '刷新间隔（小时）', '推荐 12 小时自动更新一次频道与 EPG。');
		o.depends('refresh_enabled', '1');
		o.datatype = 'uinteger';
		o.placeholder = '12';

		o = s.taboption('epg', form.Flag, 'strm_enabled', '生成 Jellyfin 7天回放媒体库（STRM）', '自动把近 7 天已播节目生成 .strm 文件，可在 Jellyfin 添加媒体库直接点播回看。');
		o.default = o.disabled;

		o = s.taboption('epg', form.Value, 'strm_base_url', '路由器访问地址（写入 STRM）', '局域网访问路由器的 HTTP 地址，例如 http://192.168.1.1:8088。');
		o.depends('strm_enabled', '1');
		o.datatype = 'url';
		o.rmempty = true;
		o.placeholder = 'http://192.168.1.1:8088';

		o = s.taboption('epg', form.Value, 'strm_dir', 'STRM 文件存放目录', '建议放在路由器空间充足的持久化目录，默认 /etc/multicast-relay/strm。');
		o.depends('strm_enabled', '1');
		o.placeholder = '/etc/multicast-relay/strm';

		o = s.taboption('epg', form.Value, 'strm_retention_days', '回放保留天数', '默认 7 天。');
		o.depends('strm_enabled', '1');
		o.datatype = 'uinteger';
		o.placeholder = '7';

		// --- Tab 3: 抓包与密钥 ---
		o = s.taboption('sniff', form.Flag, 'sniff_enabled', '启用机顶盒通信被动抓包', '旁路监听官方机顶盒网口，运营商更换密钥或 Token 时可自动捕获，不影响机顶盒使用。');
		o.default = o.disabled;

		o = s.taboption('sniff', form.Flag, 'sniff_auto_extract', '自动提取密钥并热更新', '自动将捕获的新 userToken、license、sign、stbId 写入当前运营商配置并立即生效。');
		o.depends('sniff_enabled', '1');
		o.default = o.enabled;

		o = s.taboption('sniff', widgets.DeviceSelect, 'sniff_interface', '抓包监听接口', '选择官方机顶盒所在的接口或网桥（例如 br_itv）。');
		o.depends('sniff_enabled', '1');
		o.rmempty = true;
		o.noaliases = true;

		// --- Tab 4: 转码与高级（一般无需修改） ---
		o = s.taboption('advanced', form.Value, 'hwaccel_device', '硬件解码设备（Intel VAAPI/QSV）', 'x86 软路由核显渲染节点，默认 /dev/dri/renderD128。');
		o.rmempty = true;
		o.placeholder = '/dev/dri/renderD128';

		o = s.taboption('advanced', form.Value, 'max_transcode_jobs', '最大并发转码路数', '限制同时运行的硬件转码任务数量，默认 4。');
		o.datatype = 'uinteger';
		o.placeholder = '4';

		o = s.taboption('advanced', form.Flag, 'ffmpeg_fallback_direct', '转码不可用时自动降级直通', '本机未安装硬件转码库时自动回退到原始组播直出。');
		o.default = o.enabled;

		o = s.taboption('advanced', form.Value, 'max_clients', '最大并发播放客户端数', '默认 32，填 0 表示不限制。');
		o.datatype = 'uinteger';
		o.placeholder = '32';

		o = s.taboption('advanced', form.Flag, 'igmp_quickleave', 'IGMP 快速离组', '仅单台官方机顶盒时可开启，换台更快；多台机顶盒请保持关闭。');
		o.default = o.disabled;

		o = s.taboption('advanced', form.Value, 'ffmpeg_path', '自定义 FFmpeg 路径（可选）', '一般留空自动探测 /usr/bin/multicast-relay-ffmpeg 或系统 ffmpeg。');
		o.rmempty = true;
		o.placeholder = '/usr/bin/multicast-relay-ffmpeg';

		o = s.taboption('advanced', form.Value, 'ffmpeg_worker_url', '远程转码节点地址（可选）', '使用本机硬件解码请留空。');
		o.datatype = 'url';
		o.rmempty = true;
		o.placeholder = '';

		return m.render();
	}
});
