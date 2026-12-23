import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'package:file_picker/file_picker.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/calendar_reminder_bridge.dart';
import '../core/notification_service.dart';
import '../core/platform_capabilities.dart';
import '../core/theme.dart';
import '../core/l10n.dart';
import '../models/calendar_event.dart';
import '../providers/auth_gate_provider.dart';
import '../providers/chat_provider.dart';
import '../providers/gate_guard.dart';
import '../widgets/event_form.dart';
import 'app_shell.dart';
import '../core/friendly_error.dart';

const _dayKeys = ['day_short_mon', 'day_short_tue', 'day_short_wed', 'day_short_thu', 'day_short_fri', 'day_short_sat', 'day_short_sun'];

/// Below this the day list goes under the month instead of beside it.
const _wideFrom = 700.0;

class CalendarScreen extends ConsumerStatefulWidget {
  const CalendarScreen({super.key});

  @override
  ConsumerState<CalendarScreen> createState() => _CalendarScreenState();
}

class _CalendarScreenState extends ConsumerState<CalendarScreen> {
  DateTime _focused = DateTime.now();
  DateTime _selected = DateTime.now();
  final _quickAdd = TextEditingController();
  List<CalendarEvent> _events = [];
  bool _loading = true;

  /// Memo is reading what was typed into the quick add field.
  bool _reading = false;
  String? _error;
  Timer? _refreshTimer;
  CalendarReminderSync? _reminderSync;

  @override
  void initState() {
    super.initState();
    // Standalone CalendarScreen mounts (e.g. widget tests without AppShell)
    // manage their own mobile reminder stream/reconciler; inside AppShell,
    // CalendarReminderBridge already keeps one active for the whole session.
    if (notificationsSupported && !CalendarReminderBridge.isActive) {
      _reminderSync = CalendarReminderSync(
        readApi: () => ref.read(apiClientProvider),
        isAuthBlocked: () => authGateBlocked(ref.read(authGateProvider).valueOrNull),
        isMounted: () => mounted,
        onRemoteChange: () {
          if (mounted) _load(silent: true);
        },
      )..attachLifecycle();
    }
    WidgetsBinding.instance.addPostFrameCallback((_) {
      _load();
      _reminderSync?.startChangeStream();
      // Start timer only if calendar tab is already active, then keep it
      // in sync with tab switches via ref.listen below.
      if (ref.read(activeTabProvider) == calendarTabIndex) _startRefreshTimer();
    });
  }

  @override
  void dispose() {
    _refreshTimer?.cancel();
    _reminderSync?.dispose();
    _quickAdd.dispose();
    super.dispose();
  }

  void _startRefreshTimer() {
    _refreshTimer?.cancel();
    _refreshTimer =
        Timer.periodic(const Duration(seconds: 20), (_) => _load(silent: true));
  }

  Future<void> _load({bool silent = false}) async {
    // BUG-ONB11: same startup race as RoutinesScreen (IndexedStack builds
    // this at app start, before the auth gate opens). Less severe here
    // because the 20s refresh timer eventually recovers it — but only
    // after the user opens the tab, and they see a wrong error banner
    // until then. Don't produce that error in the first place.
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _error = null;
      });
      return;
    }
    if (!silent) {
      setState(() {
        _loading = true;
        _error = null;
      });
    }
    try {
      final api = ref.read(apiClientProvider);
      final month = _focused;
      final from = DateTime(month.year, month.month - 1, 1);
      final to = DateTime(month.year, month.month + 2, 1);
      final raw = await api.getCalendarEvents(from: from, to: to);
      // Paged on meanwhile: the answer for that month is on its way.
      if (!mounted || month != _focused) return;
      final events = raw.map(CalendarEvent.fromJson).toList();
      setState(() {
        _events = events;
        _loading = false;
        _error = null;
      });
      await _syncReminders();
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _error = FriendlyError.describeGeneric(e);
        _loading = false;
      });
    }
  }

  Future<void> _syncReminders() async {
    if (_reminderSync != null) {
      await _reminderSync!.syncNow();
    } else if (notificationsSupported) {
      CalendarReminderBridge.requestSync();
    }
  }

  List<CalendarEvent> _eventsForDay(DateTime day) => _events.where((e) => e.isOn(day)).toList()
    ..sort((a, b) => a.start.compareTo(b.start));

  void _say(String text) =>
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(text)));

  void _show(DateTime day) {
    final otherMonth = day.year != _focused.year || day.month != _focused.month;
    setState(() {
      if (otherMonth) _focused = DateTime(day.year, day.month);
      _selected = DateTime(day.year, day.month, day.day);
    });
    if (otherMonth) _load();
  }

  /// Goes [months] on; the day list shows the first of that month, or today.
  void _turn(int months) {
    final now = DateTime.now();
    final month = DateTime(_focused.year, _focused.month + months);
    _show(month.year == now.year && month.month == now.month ? now : month);
  }

  Future<void> _delete(CalendarEvent e) async {
    final inSeries = e.seriesId.isNotEmpty;
    // null: leave it; otherwise the id to delete.
    final id = await showDialog<String>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(L10n.t('delete')),
        content: Text(L10n.t(inSeries ? 'calendar_delete_series_confirm' : 'calendar_delete_confirm')),
        actions: [
          TextButton(onPressed: () => Navigator.pop(ctx), child: Text(L10n.t('cancel'))),
          if (inSeries)
            TextButton(
              onPressed: () => Navigator.pop(ctx, e.seriesId),
              child: Text(L10n.t('calendar_all_of_them'), style: TextStyle(color: MemoTheme.red)),
            ),
          TextButton(
            onPressed: () => Navigator.pop(ctx, e.id),
            child: Text(L10n.t(inSeries ? 'calendar_only_this' : 'delete'),
                style: TextStyle(color: MemoTheme.red)),
          ),
        ],
      ),
    );
    if (id == null || !mounted) return;
    try {
      await ref.read(apiClientProvider).deleteCalendarEvent(id);
      // Drop the OS alarm too — _load's reschedule pass only sees events
      // that still exist, so a deleted one would otherwise stay armed and
      // fire for something that is gone.
      await NotificationService.cancelReminder(e.id);
      if (mounted) await _load(silent: true);
    } catch (err) {
      if (mounted) _say(L10n.t('calendar_delete_error', {'e': FriendlyError.describeGeneric(err)}));
    }
  }

  Future<void> _saveEvent(CalendarEvent e, {required bool all}) async {
    await ref.read(apiClientProvider).saveCalendarEvent(e, all: all);
    if (!mounted) return;
    _show(e.start);
    await _load(silent: true);
  }

  /// Where a new event starts: on the chosen day at the next full hour. Late in
  /// the evening that hour is past midnight, which is right only for today.
  DateTime _newStart() {
    final now = DateTime.now();
    final hour = now.hour == 23 && !sameDay(_selected, now) ? 9 : now.hour + 1;
    return DateTime(_selected.year, _selected.month, _selected.day, hour);
  }

  /// The form for a new event on the chosen day.
  Future<void> _add({CalendarEvent? initial, String? note}) => showEventForm(
        context,
        initial: initial ??
            CalendarEvent(
              title: '',
              start: _newStart(),
            ),
        note: note,
        onSave: _saveEvent,
      );

  Future<void> _readQuickAdd() async {
    final text = _quickAdd.text.trim();
    if (text.isEmpty || _reading) return;
    setState(() => _reading = true);
    var draft = EventDraft(title: text);
    try {
      draft = EventDraft.fromJson(await ref.read(apiClientProvider).draftCalendarEvent(text));
    } catch (e) {
      // The form opens anyway, with the sentence as the title.
      debugPrint('calendar: quick add: ${FriendlyError.describeGeneric(e)}');
    }
    if (!mounted) return;
    setState(() => _reading = false);
    final start = draft.start;
    var saved = false;
    await showEventForm(
      context,
      initial: CalendarEvent(
        title: draft.title.isEmpty ? text : draft.title,
        start: start ?? _newStart(),
        repeat: draft.repeat,
      ),
      note: L10n.t(start == null
          ? 'calendar_quick_no_time'
          : draft.timeGuessed
              ? 'calendar_quick_guessed'
              : 'calendar_quick_check'),
      onSave: (e, {required all}) async {
        await _saveEvent(e, all: all);
        saved = true;
      },
    );
    if (saved && mounted) _quickAdd.clear();
  }

  Future<void> _import() async {
    try {
      // Any file: many phones do not know what an .ics file is and would show it
      // greyed out.
      final picked = await FilePicker.pickFile(
        dialogTitle: L10n.t('calendar_import'),
        type: FileType.any,
      );
      if (picked == null) return;
      final text = utf8.decode(await picked.readAsBytes(), allowMalformed: true);
      if (!mounted) return;
      final result = await ref.read(apiClientProvider).importCalendar(text);
      if (!mounted) return;
      int count(String key) {
        final n = result[key];
        return n is num ? n.toInt() : 0;
      }

      final known = count('known'), simplified = count('simplified');
      _say([
        L10n.t('calendar_imported', {'n': '${count('added')}'}),
        if (known > 0) L10n.t('calendar_imported_known', {'n': '$known'}),
        if (simplified > 0) L10n.t('calendar_imported_simplified', {'n': '$simplified'}),
      ].join(' '));
      await _load(silent: true);
    } catch (e) {
      if (mounted) _say(L10n.t('calendar_import_error', {'e': FriendlyError.describeGeneric(e)}));
    }
  }

  Future<void> _export() async {
    try {
      final data = await ref.read(apiClientProvider).exportCalendar();
      if (!mounted) return;
      final saved = await FilePicker.saveFile(
        dialogTitle: L10n.t('calendar_export'),
        fileName: 'memo-calendar.ics',
        bytes: Uint8List.fromList(utf8.encode(data)),
        mimeType: 'text/calendar',
        type: FileType.custom,
        allowedExtensions: ['ics'],
      );
      if (saved == null || !mounted) return;
      final where = saved.scheme == 'file' ? saved.toFilePath() : saved.toString();
      _say(L10n.t('calendar_exported', {'path': where}));
    } catch (e) {
      if (mounted) _say(L10n.t('calendar_export_error', {'e': FriendlyError.describeGeneric(e)}));
    }
  }

  Future<void> _open(CalendarEvent e) async {
    final action = await showDialog<String>(
      context: context,
      builder: (ctx) => _EventDetails(event: e),
    );
    if (!mounted) return;
    if (action == 'edit') {
      await showEventForm(context, initial: e, onSave: _saveEvent);
    } else if (action == 'delete') {
      await _delete(e);
    }
  }

  @override
  Widget build(BuildContext context) {
    ref.listen<int>(activeTabProvider, (prev, next) {
      if (next == calendarTabIndex) {
        // The change stream only runs where notificationsSupported (phones),
        // so on desktop and web the list is whatever the app loaded at start.
        // Reload on entry, or an event Memo just added from a chat stays
        // hidden until the 20s timer's first tick.
        if (prev != calendarTabIndex) _load(silent: true);
        _startRefreshTimer();
      } else {
        _refreshTimer?.cancel();
        _refreshTimer = null;
      }
    });
    // BUG-ONB11: loads the events initState deliberately skipped while the
    // gate was up, without making the user open the tab first.
    ref.listen<AsyncValue<AuthGateInfo>>(authGateProvider, (prev, next) {
      final wasBlocked = authGateBlocked(prev?.valueOrNull);
      final isBlocked = authGateBlocked(next.valueOrNull);
      _reminderSync?.handleAuthTransition(
        wasBlocked: wasBlocked,
        isBlocked: isBlocked,
      );
      if (wasBlocked && !isBlocked) {
        _load();
      }
    });
    if (notificationsSupported && CalendarReminderBridge.isActive) {
      ref.listen<int>(calendarRevisionProvider, (_, _) {
        if (mounted) _load(silent: true);
      });
    }
    final c = MemoTheme.of(context);

    return Scaffold(
      backgroundColor: c.bgApp,
      body: LayoutBuilder(
        builder: (context, box) {
          final wide = box.maxWidth >= _wideFrom;
          return Column(
            children: [
              _header(c, wide),
              // Same height with and without, so the month does not jump.
              SizedBox(height: 2, child: _loading ? const LinearProgressIndicator() : null),
              Expanded(
                child: wide
                    ? Row(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Expanded(
                            flex: 3,
                            child: ListView(
                              padding: const EdgeInsets.all(20),
                              children: [_quickAddField(c), _grid(c)],
                            ),
                          ),
                          VerticalDivider(width: 1, color: c.borderSoft),
                          Expanded(
                            flex: 2,
                            child: ListView(
                              padding: const EdgeInsets.fromLTRB(16, 18, 16, 20),
                              children: _day(c),
                            ),
                          ),
                        ],
                      )
                    : ListView(
                        padding: const EdgeInsets.fromLTRB(12, 12, 12, 20),
                        children: [
                          _quickAddField(c),
                          _grid(c),
                          const SizedBox(height: 16),
                          ..._day(c),
                        ],
                      ),
              ),
            ],
          );
        },
      ),
    );
  }

  Widget _header(ThemeColors c, bool wide) {
    final density = wide ? null : VisualDensity.compact;
    final month = Text('${monthName(_focused.month)} ${_focused.year}',
        overflow: TextOverflow.ellipsis,
        textAlign: TextAlign.center,
        style: TextStyle(fontSize: 15, fontWeight: FontWeight.w500, color: c.textMain));
    return Container(
      padding: EdgeInsets.fromLTRB((wide ? 20 : 8) + MemoTheme.menuInset(context),
          wide ? 14 : 8, wide ? 20 : 8, wide ? 14 : 8),
      decoration: BoxDecoration(
        color: c.bgPanel,
        border: Border(bottom: BorderSide(color: c.borderSoft)),
      ),
      child: Row(
        children: [
          if (wide) ...[
            Icon(Icons.calendar_month, color: MemoTheme.accent, size: 22),
            const SizedBox(width: 10),
            Text(L10n.t('calendar_title'),
                style: TextStyle(fontSize: 17, fontWeight: FontWeight.w600, color: c.textMain)),
            const SizedBox(width: 24),
          ],
          IconButton(
            tooltip: L10n.t('calendar_prev_month'),
            visualDensity: density,
            icon: Icon(Icons.chevron_left, color: c.textDim),
            onPressed: () => _turn(-1),
          ),
          if (wide) month else Expanded(child: month),
          IconButton(
            tooltip: L10n.t('calendar_next_month'),
            visualDensity: density,
            icon: Icon(Icons.chevron_right, color: c.textDim),
            onPressed: () => _turn(1),
          ),
          IconButton(
            tooltip: L10n.t('calendar_today'),
            visualDensity: density,
            icon: Icon(Icons.today_outlined, color: c.textDim),
            onPressed: () => _show(DateTime.now()),
          ),
          if (wide) const Spacer(),
          if (wide)
            FilledButton.icon(
              style: FilledButton.styleFrom(backgroundColor: MemoTheme.accent),
              icon: const Icon(Icons.add, size: 18),
              label: Text(L10n.t('calendar_add_event')),
              onPressed: _add,
            )
          else
            IconButton.filled(
              tooltip: L10n.t('calendar_add_event_btn'),
              visualDensity: density,
              style: IconButton.styleFrom(
                  backgroundColor: MemoTheme.accent,
                  foregroundColor: MemoTheme.of(context).textInverse),
              icon: const Icon(Icons.add),
              onPressed: _add,
            ),
          PopupMenuButton<VoidCallback>(
            tooltip: L10n.t('calendar_more'),
            icon: Icon(Icons.more_vert, color: c.textDim),
            onSelected: (run) => run(),
            itemBuilder: (_) => [
              PopupMenuItem(value: _import, child: Text(L10n.t('calendar_import'))),
              PopupMenuItem(value: _export, child: Text(L10n.t('calendar_export'))),
              PopupMenuItem(value: _load, child: Text(L10n.t('calendar_refresh'))),
            ],
          ),
        ],
      ),
    );
  }

  Widget _quickAddField(ThemeColors c) => Padding(
        padding: const EdgeInsets.only(bottom: 16),
        child: TextField(
          controller: _quickAdd,
          enabled: !_reading,
          textInputAction: TextInputAction.done,
          onSubmitted: (_) => _readQuickAdd(),
          style: TextStyle(color: c.textMain, fontSize: 14),
          decoration: InputDecoration(
            isDense: true,
            hintText: L10n.t('calendar_quick_hint'),
            hintStyle: TextStyle(color: c.textDim, fontSize: 14),
            prefixIcon: Icon(Icons.edit_calendar_outlined, size: 18, color: c.textDim),
            suffixIcon: _reading
                ? const Padding(
                    padding: EdgeInsets.all(12),
                    child: SizedBox(
                        width: 16, height: 16, child: CircularProgressIndicator(strokeWidth: 2)),
                  )
                : IconButton(
                    tooltip: L10n.t('calendar_quick_send'),
                    icon: Icon(Icons.arrow_forward, size: 18, color: MemoTheme.accent),
                    onPressed: _readQuickAdd,
                  ),
            border: const OutlineInputBorder(),
          ),
        ),
      );

  Widget _grid(ThemeColors c) {
    final firstDay = DateTime(_focused.year, _focused.month, 1);
    final daysInMonth = DateTime(_focused.year, _focused.month + 1, 0).day;
    final startOffset = (firstDay.weekday - 1) % 7; // Monday-based
    final now = DateTime.now();

    return Column(
      children: [
        Row(
          children: _dayKeys
              .map((d) => Expanded(
                    child: Center(
                      child: Text(L10n.t(d),
                          style: TextStyle(
                              color: c.textDim, fontSize: 12, fontWeight: FontWeight.w500)),
                    ),
                  ))
              .toList(),
        ),
        const SizedBox(height: 8),
        GridView.builder(
          shrinkWrap: true,
          padding: EdgeInsets.zero,
          physics: const NeverScrollableScrollPhysics(),
          gridDelegate: const SliverGridDelegateWithFixedCrossAxisCount(
            crossAxisCount: 7,
            childAspectRatio: 1.1,
          ),
          itemCount: startOffset + daysInMonth,
          itemBuilder: (_, idx) {
            if (idx < startOffset) return const SizedBox.shrink();
            final day = DateTime(_focused.year, _focused.month, idx - startOffset + 1);
            return _dayCell(c, day, isToday: sameDay(day, now));
          },
        ),
      ],
    );
  }

  Widget _dayCell(ThemeColors c, DateTime day, {required bool isToday}) {
    final isSelected = sameDay(day, _selected);
    final shape = RoundedRectangleBorder(
      borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
      side: BorderSide(color: isSelected ? MemoTheme.accent : c.borderSoft),
    );
    return Padding(
      padding: const EdgeInsets.all(3),
      child: Material(
        color: isSelected
            ? MemoTheme.accent
            : isToday
                ? MemoTheme.accentMuted
                : Colors.transparent,
        shape: shape,
        child: InkWell(
          customBorder: shape,
          onTap: () => setState(() => _selected = day),
          // The shortest way to an event on that day.
          onLongPress: () {
            setState(() => _selected = day);
            unawaited(_add());
          },
          child: Stack(
            alignment: Alignment.center,
            children: [
              Text('${day.day}',
                  style: TextStyle(
                    color: isSelected ? c.textInverse : c.textMain,
                    fontWeight: isToday ? FontWeight.bold : FontWeight.normal,
                    fontSize: 13,
                  )),
              if (!isSelected && _events.any((e) => e.isOn(day)))
                Positioned(
                  bottom: 6,
                  child: Container(
                    width: 5,
                    height: 5,
                    decoration: BoxDecoration(color: MemoTheme.accent, shape: BoxShape.circle),
                  ),
                ),
            ],
          ),
        ),
      ),
    );
  }

  /// The chosen day: its events, or why there are none.
  List<Widget> _day(ThemeColors c) {
    final events = _eventsForDay(_selected);
    final error = _error;
    return [
      Row(
        children: [
          Expanded(
            child: Text('${_selected.day} ${monthName(_selected.month)}',
                style: TextStyle(fontSize: 15, fontWeight: FontWeight.w600, color: c.textMain)),
          ),
          TextButton.icon(
            onPressed: _add,
            icon: const Icon(Icons.add, size: 16),
            label: Text(L10n.t('calendar_add')),
          ),
        ],
      ),
      const SizedBox(height: 6),
      if (error != null)
        Wrap(
          spacing: 8,
          crossAxisAlignment: WrapCrossAlignment.center,
          children: [
            Text(L10n.t('calendar_load_error', {'e': error}), style: TextStyle(color: c.textDim)),
            TextButton(onPressed: _load, child: Text(L10n.t('retry'))),
          ],
        )
      else if (events.isEmpty) ...[
        Text(L10n.t('calendar_no_events_day'), style: TextStyle(color: c.textDim, fontSize: 13)),
        // The first time there is nothing anywhere: say what this is for.
        if (_events.isEmpty && !_loading) ...[
          const SizedBox(height: 12),
          Text(L10n.t('calendar_empty_desc'),
              style: TextStyle(fontSize: 13, height: 1.4, color: c.textDim)),
        ],
      ] else
        for (final e in events) _eventTile(c, e),
    ];
  }

  Widget _eventTile(ThemeColors c, CalendarEvent e) {
    final icon = switch (e.source) {
      'whatsapp' => Icons.message_outlined,
      'mail' => Icons.mail_outline,
      'chat' => Icons.smart_toy_outlined,
      _ => Icons.event_outlined,
    };
    final dim = TextStyle(color: c.textDim, fontSize: 12);
    // One that began on an earlier day has no start time today.
    final time = e.allDay || !sameDay(e.start, _selected)
        ? L10n.t('calendar_all_day')
        : clockTime(e.start);
    final repeat = e.repeat;
    final shape = RoundedRectangleBorder(
      borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
      side: BorderSide(color: c.borderSoft),
    );

    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 5),
      child: Material(
        color: c.bgElement,
        shape: shape,
        child: InkWell(
          customBorder: shape,
          onTap: () => _open(e),
          child: Padding(
            padding: const EdgeInsets.fromLTRB(12, 8, 4, 8),
            child: Row(
              children: [
                Icon(icon, size: 18, color: MemoTheme.accent),
                const SizedBox(width: 10),
                ConstrainedBox(
                  constraints: const BoxConstraints(maxWidth: 72),
                  child: Text(time, style: dim.copyWith(fontWeight: FontWeight.w600)),
                ),
                const SizedBox(width: 12),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Row(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Flexible(
                            child: Text(e.title,
                                style: TextStyle(
                                    color: c.textMain, fontWeight: FontWeight.w500, fontSize: 14)),
                          ),
                          if (e.hasInvalidDate) ...[
                            const SizedBox(width: 6),
                            Tooltip(
                              message: L10n.t('received_an_invalid_date_from_the_server_the_time_'),
                              child: Icon(Icons.warning_amber_rounded,
                                  size: 14, color: MemoTheme.warmBrown),
                            ),
                          ],
                        ],
                      ),
                      if (repeat != null) Text(repeat.text, style: dim),
                      if (e.contactName.isNotEmpty) Text(e.contactName, style: dim),
                      if (e.description.isNotEmpty)
                        Text(e.description,
                            maxLines: 2, overflow: TextOverflow.ellipsis, style: dim),
                    ],
                  ),
                ),
                IconButton(
                  tooltip: L10n.t('calendar_delete_event'),
                  icon: Icon(Icons.delete_outline, size: 18, color: c.textDim),
                  onPressed: () => _delete(e),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// Everything about one event. Closes with 'edit' or 'delete' when that is what
/// the person wants to do next.
class _EventDetails extends StatelessWidget {
  const _EventDetails({required this.event});

  final CalendarEvent event;

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final repeat = event.repeat;
    Widget line(IconData icon, String text) => Padding(
          padding: const EdgeInsets.only(bottom: 8),
          child: Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Icon(icon, size: 16, color: c.textDim),
              const SizedBox(width: 8),
              Expanded(
                child: Text(text, style: TextStyle(fontSize: 13, height: 1.35, color: c.textMain)),
              ),
            ],
          ),
        );
    return AlertDialog(
      backgroundColor: c.bgPanel,
      title: Text(event.title, style: TextStyle(color: c.textMain)),
      content: SizedBox(
        width: 420,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              line(Icons.schedule_outlined, event.whenText),
              if (repeat != null) line(Icons.repeat, repeat.text),
              if (event.contactName.isNotEmpty) line(Icons.person_outline, event.contactName),
              if (event.description.isNotEmpty)
                SelectableText(event.description,
                    style: TextStyle(fontSize: 13.5, height: 1.45, color: c.textMain)),
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(context, 'delete'),
          child: Text(L10n.t('delete'), style: TextStyle(color: MemoTheme.red)),
        ),
        TextButton(
          onPressed: () => Navigator.pop(context, 'edit'),
          child: Text(L10n.t('edit')),
        ),
        FilledButton(
          style: FilledButton.styleFrom(backgroundColor: MemoTheme.accent),
          onPressed: () => Navigator.pop(context),
          child: Text(L10n.t('close')),
        ),
      ],
    );
  }
}
