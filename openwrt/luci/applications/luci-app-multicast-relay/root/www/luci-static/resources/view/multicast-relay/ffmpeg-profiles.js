'use strict';
'require view';
'require form';

return view.extend({
	render: function() {
		var m, s, o;

		m = new form.Map(
			'multicast-relay',
			'IPTV 组播中继 - 转码模板',
			'系统已内置开箱即用的 Intel VAAPI 1080p 硬件转码与 4K/HEVC 原画直通模板，普通用户无需修改；如需微调参数可点击对应模板右侧“编辑”。'
		);

		s = m.section(form.GridSection, 'ffmpeg_profile', '已配置模板');
		s.anonymous = true;
		s.addremove = true;
		s.nodescriptions = true;
		s.sortable = true;

		o = s.option(form.Flag, 'enabled', '启用');
		o.default = o.enabled;
		o.editable = true;

		o = s.option(form.Value, 'label', '名称');
		o.rmempty = true;
		o.placeholder = 'H.264 1080p 硬件转码';

		o = s.option(form.Value, 'name', '路径标识', '仅支持字母、数字、点、下划线和连字符，对应播放地址 /<路径标识>/...');
		o.rmempty = false;
		o.placeholder = 'hls-h264-1080p-mpegts';
		o.validate = function(section_id, value) {
			if (!/^[A-Za-z0-9._-]+$/.test(value || ''))
				return '仅支持字母、数字、点、下划线和连字符。';
			return true;
		};

		o = s.option(form.Value, 'description', '用途说明');
		o.rmempty = true;

		o = s.option(form.ListValue, 'hls_segment_type', '封装格式');
		o.value('', '默认');
		o.value('mpegts', 'MPEG-TS');
		o.value('fmp4', 'fMP4（适合 4K HEVC）');
		o.rmempty = true;
		o.modalonly = true;

		o = s.option(form.Value, 'hls_segment_ext', '切片后缀');
		o.placeholder = '.ts / .m4s';
		o.rmempty = true;
		o.modalonly = true;

		o = s.option(form.TextValue, 'ffmpeg_input_args', 'FFmpeg 输入参数（高级）', '插在 -i 之前的硬解参数，一般保持默认即可。');
		o.rows = 2;
		o.rmempty = true;
		o.modalonly = true;

		o = s.option(form.TextValue, 'ffmpeg_args', 'FFmpeg 输出参数（高级）', '插在 -i 之后的编码参数，不要包含 -f hls 等切片选项。');
		o.rows = 4;
		o.rmempty = true;
		o.modalonly = true;

		return m.render();
	}
});
