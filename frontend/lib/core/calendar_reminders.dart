import 'dart:convert';
import 'l10n.dart';
import 'notification_service.dart';

class CalendarReminder {
  final String id;
  final String title;
  final DateTime startUtc;

  /// When the event was written down; null when the backend did not say.
  final DateTime? createdUtc;

  /// Rings in the morning of its day; [startUtc] is that moment.
  final bool allDay;
  const CalendarReminder(this.id, this.title, this.startUtc,
      {this.createdUtc, this.allDay = false});

  /// When the backend reminds of an all-day event, too.
  static const _allDayHour = 9;
  static CalendarReminder? fromJson(Map<String, dynamic> json) {
    final id = json['id'], title = json['title'], start = json['start_time'];
    if (id is! String || id.isEmpty || title is! String || start is! String) {
      return null;
    }
    var time = DateTime.tryParse(start);
    if (time == null) return null;
    final allDay = json['all_day'] == true;
    if (allDay) {
      // The day as it is written, wherever this phone is.
      final day = start.length < 10 ? null : DateTime.tryParse(start.substring(0, 10));
      if (day == null) return null;
      time = DateTime(day.year, day.month, day.day, _allDayHour);
    }
    final created = json['created_at'];
    return CalendarReminder(
      id,
      title,
      time.toUtc(),
      createdUtc: created is String ? DateTime.tryParse(created)?.toUtc() : null,
      allDay: allDay,
    );
  }
}

/// Full snapshot reconciliation; commit fingerprints after all OS calls succeed.
class CalendarReminderReconciler {
  final Future<Set<String>> Function() pending;
  final Future<void> Function(String) cancel;

  /// Arms the alarm this many minutes before the event; 0 is at its start.
  final Future<void> Function(CalendarReminder, int) schedule;
  CalendarReminderReconciler({
    required this.pending,
    required this.cancel,
    required this.schedule,
  });
  Set<String> _armed = {};
  String? _fingerprint;

  /// iOS keeps 64 alarms of an app and drops the rest without a word; Android
  /// refuses more than 500. The next ones are what counts: every start of the app
  /// and every change arms again.
  static const maxArmed = 60;
  Future<void> _tail = Future.value();
  void invalidate() => _fingerprint = null;
  Future<void> sync(List<CalendarReminder> events, int lead, DateTime now) {
    final copy = List<CalendarReminder>.of(events);
    final next = _tail
        .catchError((Object _) {})
        .then((_) => _sync(copy, lead, now));
    _tail = next;
    return next;
  }

  Future<void> _sync(
    List<CalendarReminder> events,
    int lead,
    DateTime now,
  ) async {
    final desired = <String, CalendarReminder>{};
    final before = <String, int>{};
    final byStart = List<CalendarReminder>.of(events)
      ..sort((a, b) => a.startUtc.compareTo(b.startUtc));
    for (final e in byStart) {
      if (desired.length >= maxArmed) break;
      final minutes = NotificationService.minutesBeforeFor(
        startUtc: e.startUtc,
        leadMinutes: e.allDay ? 0 : lead,
        nowUtc: now,
        createdUtc: e.createdUtc,
      );
      if (minutes == null) continue;
      desired[e.id] = e;
      before[e.id] = minutes;
    }
    final sorted = desired.values.toList()
      ..sort((a, b) => a.id.compareTo(b.id));
    final fingerprint = jsonEncode([
      lead,
      L10n.locale.name,
      for (final e in sorted)
        [e.id, e.title, e.startUtc.toIso8601String(), before[e.id]],
    ]);
    if (fingerprint == _fingerprint) return;
    final previous = {..._armed, ...await pending()};
    for (final id in previous.difference(desired.keys.toSet())) {
      await cancel(id);
    }
    for (final e in sorted) {
      await schedule(e, before[e.id]!);
    }
    _armed = desired.keys.toSet();
    _fingerprint = fingerprint;
  }
}
