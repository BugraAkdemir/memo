import 'package:flutter/material.dart';

import '../core/friendly_error.dart';
import '../core/l10n.dart';
import '../core/theme.dart';
import '../models/calendar_event.dart';
import '../models/routine.dart' show routineDayName, routineDayOrder;

/// Opens the form for a new or an existing event. [onSave] gets what was entered;
/// all is true when every date of a repeating event is to change. It throws when
/// it did not work; the form stays open and says why.
Future<void> showEventForm(
  BuildContext context, {
  required CalendarEvent initial,
  required Future<void> Function(CalendarEvent event, {required bool all}) onSave,
  String? note,
}) =>
    showDialog<void>(
      context: context,
      builder: (_) => EventForm(initial: initial, onSave: onSave, note: note),
    );

class EventForm extends StatefulWidget {
  const EventForm({super.key, required this.initial, required this.onSave, this.note});

  /// Without an id it is a new event.
  final CalendarEvent initial;
  final Future<void> Function(CalendarEvent event, {required bool all}) onSave;

  /// Shown above the fields: what the person should check.
  final String? note;

  @override
  State<EventForm> createState() => _EventFormState();
}

class _EventFormState extends State<EventForm> {
  late final _title = TextEditingController(text: widget.initial.title);
  late final _description = TextEditingController(text: widget.initial.description);
  late DateTime _start = widget.initial.start;

  /// Shown to the person: the last day of an all-day event, not the midnight after.
  late DateTime? _end = widget.initial.allDay ? widget.initial.lastDay : widget.initial.end;
  late bool _allDay = widget.initial.allDay;
  late String? _freq = widget.initial.repeat?.freq;
  late final Set<int> _days = {...?widget.initial.repeat?.days};
  late DateTime? _until = widget.initial.repeat?.until;

  /// Change every date of the series, not only the one that was opened.
  bool _all = false;
  bool _saving = false;
  String? _error;

  bool get _isNew => widget.initial.id.isEmpty;
  bool get _inSeries => widget.initial.seriesId.isNotEmpty;
  bool get _canRepeat => !_inSeries || _all;

  @override
  void dispose() {
    _title.dispose();
    _description.dispose();
    super.dispose();
  }

  Future<DateTime?> _pickDay(DateTime initial) => showDatePicker(
        context: context,
        initialDate: initial,
        firstDate: DateTime(2000),
        lastDate: DateTime(2100),
      );

  Future<TimeOfDay?> _pickTime(DateTime initial) => showTimePicker(
        context: context,
        initialTime: TimeOfDay.fromDateTime(initial),
        builder: (context, child) => MediaQuery(
          data: MediaQuery.of(context).copyWith(alwaysUse24HourFormat: true),
          child: child!,
        ),
      );

  /// Moves the start; the end keeps its distance, and an event on one weekday
  /// follows to the new one.
  void _moveStart(DateTime to) {
    setState(() {
      final end = _end;
      if (end != null) {
        final days = DateTime.utc(to.year, to.month, to.day)
            .difference(DateTime.utc(_start.year, _start.month, _start.day))
            .inDays;
        final minutes = (to.hour - _start.hour) * 60 + to.minute - _start.minute;
        _end = DateTime(end.year, end.month, end.day + days, end.hour, end.minute + minutes);
      }
      if (_days.length == 1 && _days.contains(_start.weekday % 7)) {
        _days
          ..clear()
          ..add(to.weekday % 7);
      }
      _start = to;
    });
  }

  Future<void> _pickStartDay() async {
    final d = await _pickDay(_start);
    if (d == null || !mounted) return;
    _moveStart(DateTime(d.year, d.month, d.day, _start.hour, _start.minute));
  }

  Future<void> _pickStartTime() async {
    final t = await _pickTime(_start);
    if (t == null || !mounted) return;
    _moveStart(DateTime(_start.year, _start.month, _start.day, t.hour, t.minute));
  }

  Future<void> _pickEndDay() async {
    final d = await _pickDay(_end ?? _start);
    if (d == null || !mounted) return;
    final now = _end ?? _start;
    setState(() => _end = DateTime(d.year, d.month, d.day, now.hour, now.minute));
  }

  Future<void> _pickEndTime() async {
    final now = _end ?? _start.add(const Duration(hours: 1));
    final t = await _pickTime(now);
    if (t == null || !mounted) return;
    setState(() => _end = DateTime(now.year, now.month, now.day, t.hour, t.minute));
  }

  void _setFreq(String? freq) => setState(() {
        _freq = freq;
        if (freq == 'weekly' && _days.isEmpty) _days.add(_start.weekday % 7);
      });

  EventRepeat? get _repeat {
    final freq = _freq;
    if (freq == null || !_canRepeat) return null;
    final before = widget.initial.repeat;
    return EventRepeat(
      freq: freq,
      // "Every other week" comes from another calendar; it stays.
      interval: before != null && before.freq == freq ? before.interval : 1,
      days: freq == 'weekly' ? routineDayOrder.where(_days.contains).toList() : const [],
      until: _until,
    );
  }

  DateTime _midnight(DateTime d) => DateTime(d.year, d.month, d.day);

  String? _problem() {
    if (_title.text.trim().isEmpty) return L10n.t('please_enter_title');
    final end = _end;
    if (end != null) {
      final first = _allDay ? _midnight(_start) : _start;
      if ((_allDay ? _midnight(end) : end).isBefore(first)) return L10n.t('calendar_end_before_start');
    }
    final until = _until;
    if (_repeat != null && until != null && _midnight(until).isBefore(_midnight(_start))) {
      return L10n.t('calendar_until_before_start');
    }
    return null;
  }

  Future<void> _save() async {
    final problem = _problem();
    if (problem != null) {
      setState(() => _error = problem);
      return;
    }
    setState(() {
      _saving = true;
      _error = null;
    });
    try {
      await widget.onSave(
        CalendarEvent(
          id: widget.initial.id,
          title: _title.text.trim(),
          start: _allDay ? _midnight(_start) : _start,
          end: _allDay ? addDays(_midnight(_end ?? _start), 1) : _end,
          allDay: _allDay,
          description: _description.text.trim(),
          repeat: _repeat,
        ),
        all: _all,
      );
      if (mounted) Navigator.pop(context);
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _saving = false;
        _error = L10n.t(_isNew ? 'calendar_add_error' : 'calendar_save_error',
            {'e': FriendlyError.describeGeneric(e)});
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final dim = TextStyle(fontSize: 12.5, height: 1.35, color: c.textDim);
    final end = _end;
    final note = widget.note;
    final error = _error;
    return AlertDialog(
      backgroundColor: c.bgPanel,
      insetPadding: const EdgeInsets.symmetric(horizontal: 16, vertical: 24),
      title: Text(
        L10n.t(_isNew ? 'calendar_new_event_title' : 'calendar_edit_event_title'),
        style: TextStyle(color: c.textMain),
      ),
      content: SizedBox(
        width: 420,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              if (note != null) ...[
                Text(note, style: dim),
                const SizedBox(height: 10),
              ],
              TextField(
                controller: _title,
                autofocus: _isNew,
                style: TextStyle(color: c.textMain),
                decoration: InputDecoration(labelText: L10n.t('calendar_field_title')),
              ),
              const SizedBox(height: 12),
              _labelled(
                c,
                L10n.t('calendar_starts'),
                [
                  _pickButton(longDate(_start), Icons.event_outlined, _pickStartDay),
                  if (!_allDay) _pickButton(clockTime(_start), Icons.schedule_outlined, _pickStartTime),
                ],
              ),
              _labelled(
                c,
                L10n.t('calendar_ends'),
                [
                  if (_allDay || (end != null && !sameDay(end, _start)))
                    _pickButton(longDate(end ?? _start), Icons.event_outlined, _pickEndDay),
                  if (!_allDay)
                    _pickButton(end == null ? L10n.t('calendar_no_end') : clockTime(end),
                        Icons.schedule_outlined, _pickEndTime),
                  if (!_allDay && end != null)
                    IconButton(
                      tooltip: L10n.t('calendar_remove_end'),
                      icon: Icon(Icons.close, size: 18, color: c.textDim),
                      onPressed: () => setState(() => _end = null),
                    ),
                ],
              ),
              Row(
                children: [
                  Expanded(
                    child: Text(L10n.t('calendar_all_day'), style: TextStyle(color: c.textMain)),
                  ),
                  Switch(
                    value: _allDay,
                    activeThumbColor: MemoTheme.accent,
                    onChanged: (on) => setState(() {
                      _allDay = on;
                      _end = null;
                      if (!on && _start.hour == 0 && _start.minute == 0) {
                        _start = DateTime(_start.year, _start.month, _start.day, 9);
                      }
                    }),
                  ),
                ],
              ),
              if (_inSeries) ...[
                const SizedBox(height: 8),
                Wrap(
                  spacing: 8,
                  runSpacing: 6,
                  children: [
                    ChoiceChip(
                      label: Text(L10n.t('calendar_only_this')),
                      selected: !_all,
                      onSelected: (_) => setState(() => _all = false),
                    ),
                    ChoiceChip(
                      label: Text(L10n.t('calendar_all_of_them')),
                      selected: _all,
                      onSelected: (_) => setState(() => _all = true),
                    ),
                  ],
                ),
              ],
              if (_canRepeat) ..._repeatFields(c),
              const SizedBox(height: 12),
              TextField(
                controller: _description,
                minLines: 1,
                maxLines: 6,
                style: TextStyle(color: c.textMain),
                decoration: InputDecoration(labelText: L10n.t('calendar_field_desc_optional')),
              ),
              if (error != null) ...[
                const SizedBox(height: 10),
                Text(error, style: TextStyle(color: MemoTheme.red)),
              ],
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: _saving ? null : () => Navigator.pop(context),
          child: Text(L10n.t('cancel')),
        ),
        FilledButton(
          style: FilledButton.styleFrom(backgroundColor: MemoTheme.accent),
          onPressed: _saving ? null : _save,
          child: Text(L10n.t(_isNew ? 'calendar_add' : 'save')),
        ),
      ],
    );
  }

  List<Widget> _repeatFields(ThemeColors c) {
    final until = _until;
    return [
      const SizedBox(height: 8),
      _labelled(c, L10n.t('calendar_repeats'), [
        DropdownButton<String?>(
          value: _freq,
          items: [
            DropdownMenuItem<String?>(value: null, child: Text(L10n.t('repeat_never'))),
            for (final f in EventRepeat.frequencies)
              DropdownMenuItem<String?>(value: f, child: Text(EventRepeat.frequencyName(f))),
          ],
          onChanged: _setFreq,
        ),
      ]),
      if (_freq == 'weekly')
        Padding(
          padding: const EdgeInsets.only(bottom: 8),
          child: Wrap(
            spacing: 6,
            runSpacing: 6,
            children: [
              for (final day in routineDayOrder)
                FilterChip(
                  label: Text(routineDayName(day)),
                  showCheckmark: false,
                  selected: _days.contains(day),
                  onSelected: (on) => setState(() {
                    // Without a day it would never happen.
                    if (on) {
                      _days.add(day);
                    } else if (_days.length > 1) {
                      _days.remove(day);
                    }
                  }),
                ),
            ],
          ),
        ),
      if (_freq != null)
        _labelled(c, L10n.t('calendar_repeat_ends'), [
          _pickButton(
            until == null ? L10n.t('calendar_repeat_forever') : longDate(until),
            Icons.event_busy_outlined,
            () async {
              final first = until == null || until.isBefore(_start) ? _start : until;
              final d = await _pickDay(first);
              if (d != null && mounted) setState(() => _until = d);
            },
          ),
          if (until != null)
            IconButton(
              tooltip: L10n.t('calendar_repeat_forever'),
              icon: Icon(Icons.close, size: 18, color: c.textDim),
              onPressed: () => setState(() => _until = null),
            ),
        ]),
    ];
  }

  Widget _labelled(ThemeColors c, String label, List<Widget> children) => Padding(
        padding: const EdgeInsets.only(bottom: 8),
        child: Wrap(
          spacing: 8,
          runSpacing: 4,
          crossAxisAlignment: WrapCrossAlignment.center,
          children: [
            SizedBox(width: 72, child: Text(label, style: TextStyle(fontSize: 13, color: c.textDim))),
            ...children,
          ],
        ),
      );

  Widget _pickButton(String text, IconData icon, VoidCallback onPressed) => OutlinedButton.icon(
        onPressed: onPressed,
        icon: Icon(icon, size: 16),
        label: Text(text),
      );
}
