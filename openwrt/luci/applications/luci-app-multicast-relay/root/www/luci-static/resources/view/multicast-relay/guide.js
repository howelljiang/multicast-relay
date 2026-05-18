'use strict';
'require view';
'require rpc';

var callGuide = rpc.declare({
	object: 'luci.multicast-relay',
	method: 'guide',
	params: [ 'date' ],
	expect: { '': {} }
});

function pad2(value) {
	return String(value).padStart(2, '0');
}

function formatDate(date) {
	return '%04d-%s-%s'.format(date.getFullYear(), pad2(date.getMonth() + 1), pad2(date.getDate()));
}

function parseDate(value) {
	var parts = (value || '').split('-');
	if (parts.length != 3)
		return new Date();
	return new Date(Number(parts[0]), Number(parts[1]) - 1, Number(parts[2]));
}

function addDays(value, days) {
	var date = parseDate(value);
	date.setDate(date.getDate() + days);
	return formatDate(date);
}

function selectedDate() {
	var params = new URLSearchParams(window.location.search);
	return params.get('date') || formatDate(new Date());
}

function navigate(date) {
	var url = new URL(window.location.href);
	url.searchParams.set('date', date);
	window.location.href = url.toString();
}

function formatTime(value) {
	if (!value)
		return '--:--';
	return String(value).slice(0, 5);
}

function renderIcon(logo) {
	if (!logo)
		return null;
	return E('img', {
		'src': logo,
		'style': 'max-width: 42px; max-height: 28px; object-fit: contain; margin-right: 6px; vertical-align: middle;'
	});
}

function programHour(program) {
	var parts = String(program.start || '').split(':');
	if (parts.length < 2)
		return -1;
	var hour = Number(parts[0]);
	return isNaN(hour) ? -1 : hour;
}

function renderProgram(program) {
	return E('div', {
		'style': 'margin-bottom: 6px; padding: 4px; border-left: 3px solid #37c; background: rgba(51, 119, 204, 0.08);',
		'title': program.desc || ''
	}, [
		E('strong', [ program.title || '-' ]),
		E('br'),
		E('small', [ '%s - %s'.format(formatTime(program.start), formatTime(program.stop)) ])
	]);
}

function renderNavigation(date) {
	var input = E('input', {
		'type': 'date',
		'value': date,
		'change': function(ev) {
			if (ev.target.value)
				navigate(ev.target.value);
		}
	});

	return E('div', { 'class': 'cbi-section' }, [
		E('button', {
			'class': 'btn cbi-button',
			'click': function() { navigate(addDays(date, -1)); }
		}, [ _('Previous day') ]),
		' ',
		E('button', {
			'class': 'btn cbi-button cbi-button-apply',
			'click': function() { navigate(formatDate(new Date())); }
		}, [ _('Today') ]),
		' ',
		E('button', {
			'class': 'btn cbi-button',
			'click': function() { navigate(addDays(date, 1)); }
		}, [ _('Next day') ]),
		' ',
		input
	]);
}

function renderGuide(guide) {
	var channels = guide.channels || [];
	if (!channels.length)
		return E('p', [ E('em', [ _('No guide data available.') ]) ]);

	var header = [ E('th', { 'style': 'min-width: 160px;' }, [ _('Channel') ]) ];
	for (var h = 0; h < 24; h++)
		header.push(E('th', { 'style': 'min-width: 160px;' }, [ '%s:00'.format(pad2(h)) ]));

	var rows = [ E('tr', header) ];
	channels.forEach(function(ch) {
		var buckets = [];
		for (var i = 0; i < 24; i++)
			buckets.push([]);

		(ch.programs || []).forEach(function(program) {
			var hour = programHour(program);
			if (hour >= 0 && hour < 24)
				buckets[hour].push(program);
		});

		var channelCell = [ renderIcon(ch.logo), E('span', [ ch.name || ch.id || '-' ]) ];
		var cells = [ E('td', { 'style': 'position: sticky; left: 0; background: inherit; z-index: 1;' }, channelCell) ];
		for (var h = 0; h < 24; h++) {
			cells.push(E('td', { 'style': 'vertical-align: top; min-width: 160px;' },
				buckets[h].length ? buckets[h].map(renderProgram) : [ E('span', { 'class': 'hide-open' }, [ '-' ]) ]));
		}
		rows.push(E('tr', cells));
	});

	return E('div', { 'class': 'cbi-section' }, [
		E('h3', [ _('Program Guide') ]),
		E('div', { 'style': 'overflow-x: auto;' }, [
			E('table', { 'class': 'table' }, rows)
		])
	]);
}

return view.extend({
	load: function() {
		return callGuide(selectedDate());
	},

	render: function(guide) {
		var date = (guide && guide.date) || selectedDate();
		return E('div', {}, [
			E('h2', [ _('IPTV Multicast Relay - Program Guide') ]),
			renderNavigation(date),
			renderGuide(guide || {})
		]);
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
