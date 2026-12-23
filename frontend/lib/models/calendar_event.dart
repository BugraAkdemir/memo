import '../core/l10n.dart';
import 'routine.dart';

String _two(int n) => n.toString().padLeft(2, '0');

const _monthKeys = [
  'month_january', 'month_february', 'month_march', 'month_april',
  'month_may', 'month_june', 'month_july', 'month_august',
  'month_september', 'month_october', 'month_november', 'month_december',
];

String monthName(int month) => L10n.t(_monthKeys[month - 1]);

/// "24 December 2026".
String longDate(DateTime d) => '${d.day} ${monthName(d.month)} ${d.year}';

/// "14:30".
String clockTime(DateTime t) => '${_two(t.hour)}:${_two(t.minute)}';

/// [t] as this device's clock shows it, with its distance from UTC. The backend
/// needs that to keep a repeating event at the same hour: a time in UTC does not
/// say where the person is.
String isoWithOffset(DateTime t) {
  final local = t.toLocal();
  final offset = local.timeZoneOffset;
  final minutes = offset.inMinutes.abs();
  return '${local.toIso8601String().split('.').first}'
      '${offset.isNegative ? '-' : '+'}${_two(minutes ~/ 60)}:${_two(minutes % 60)}';
}

bool sameDay(DateTime a, DateTime b) =>
    a.year == b.year && a.month == b.month && a.day == b.day;

/// The day [days] after [d], at the same time of day.
DateTime addDays(DateTime d, int days) =>
    DateTime(d.year, d.month, d.day + days, d.hour, d.minute);

/// When an event comes again.
class EventRepeat {
  const EventRepeat({
    required this.freq,
    this.interval = 1,
    this.days = const [],
    this.until,
  });

  /// In the order they are offered.
  static const frequencies = ['daily', 'weekly', 'monthly', 'yearly'];

  final String freq;

  /// 2 is every other day, week, month or year.
  final int interval;

  /// The weekdays of a weekly event, 0 is Sunday.
  final List<int> days;

  /// The last day it can happen.
  final DateTime? until;

  static EventRepeat? fromJson(Object? json) {
    if (json is! Map) return null;
    final freq = json['freq'], interval = json['interval'], days = json['days'], until = json['until'];
    if (freq is! String || !frequencies.contains(freq)) return null;
    return EventRepeat(
      freq: freq,
      interval: interval is num && interval >= 1 ? interval.toInt() : 1,
      days: days is List ? days.whereType<num>().map((d) => d.toInt()).toList() : const [],
      until: until is String ? DateTime.tryParse(until) : null,
    );
  }

  Map<String, dynamic> toJson() => {
        'freq': freq,
        'interval': interval,
        if (freq == 'weekly') 'days': days,
        if (until != null) 'until': '${until!.year}-${_two(until!.month)}-${_two(until!.day)}',
      };

  static String frequencyName(String freq) => L10n.t('repeat_$freq');

  /// "Mon, Wed", "Every 2 weeks (Mon)", "Every month until 30 June 2027".
  String get text {
    final weekly = freq == 'weekly' && days.isNotEmpty;
    final base = interval == 1
        ? (weekly ? routineDaysText(days) : frequencyName(freq))
        : L10n.t('repeat_n_$freq', {'n': '$interval'}) + (weekly ? ' (${routineDaysText(days)})' : '');
    final last = until;
    return last == null ? base : L10n.t('repeat_until', {'repeat': base, 'date': longDate(last)});
  }
}

/// A calendar event as /api/calendar/events returns it. An event that repeats is
/// listed once for every date.
class CalendarEvent {
  const CalendarEvent({
    this.id = '',
    this.seriesId = '',
    required this.title,
    required this.start,
    this.end,
    this.allDay = false,
    this.description = '',
    this.source = 'manual',
    this.contactName = '',
    this.repeat,
    this.hasInvalidDate = false,
  });

  final String id;

  /// Set on one date of an event that repeats.
  final String seriesId;
  final String title;
  final DateTime start;

  /// For an all-day event the midnight after its last day.
  final DateTime? end;
  final bool allDay;
  final String description;
  final String source;
  final String contactName;
  final EventRepeat? repeat;

  // True when the backend sent a start_time that failed to parse (start
  // falls back to DateTime.now() in that case, same as when it's missing
  // outright — but a parse *failure* means the event's real time is unknown,
  // not just unset, so the UI flags it instead of quietly showing "now" as
  // if that were the actual scheduled time).
  final bool hasInvalidDate;

  factory CalendarEvent.fromJson(Map<String, dynamic> j) {
    String text(String key, [String otherwise = '']) {
      final v = j[key];
      return v is String ? v : otherwise;
    }

    final allDay = j['all_day'] == true;
    final start = _time(text('start_time'), allDay);
    return CalendarEvent(
      id: text('id'),
      seriesId: text('series_id'),
      title: text('title'),
      start: start ?? DateTime.now(),
      end: _time(text('end_time'), allDay),
      allDay: allDay,
      description: text('description'),
      source: text('source', 'manual'),
      contactName: text('contact_name'),
      repeat: EventRepeat.fromJson(j['repeat']),
      hasInvalidDate: start == null && text('start_time').isNotEmpty,
    );
  }

  /// The day of an all-day event is the one that is written there, wherever this
  /// device is.
  static DateTime? _time(String value, bool allDay) {
    final t = DateTime.tryParse(value);
    if (t == null) return null;
    if (!allDay || value.length < 10) return t.toLocal();
    final day = DateTime.tryParse(value.substring(0, 10));
    return day == null ? null : DateTime(day.year, day.month, day.day);
  }

  /// What the backend needs to save it.
  Map<String, dynamic> toJson() => {
        'title': title,
        'start_time': isoWithOffset(start),
        if (end != null) 'end_time': isoWithOffset(end!),
        'all_day': allDay,
        'description': description,
        if (repeat != null) 'repeat': repeat!.toJson(),
      };

  /// Whether it takes place on [day], also when it began earlier.
  bool isOn(DateTime day) {
    if (sameDay(start, day)) return true;
    final last = end;
    return last != null &&
        start.isBefore(day) &&
        last.isAfter(DateTime(day.year, day.month, day.day));
  }

  /// The last day of an all-day event.
  DateTime get lastDay => end == null ? start : addDays(end!, -1);

  /// "24 December 2026 · 14:30 – 15:30".
  String get whenText {
    final to = end;
    if (allDay) {
      return lastDay.isAfter(start)
          ? '${longDate(start)} – ${longDate(lastDay)}'
          : '${longDate(start)} · ${L10n.t('calendar_all_day')}';
    }
    final from = '${longDate(start)} · ${clockTime(start)}';
    if (to == null || !to.isAfter(start)) return from;
    return sameDay(start, to)
        ? '$from – ${clockTime(to)}'
        : '$from – ${longDate(to)} · ${clockTime(to)}';
  }
}

/// What Memo understood of a sentence typed into the calendar.
class EventDraft {
  const EventDraft({required this.title, this.start, this.timeGuessed = false, this.repeat});

  final String title;

  /// Null when no time was understood.
  final DateTime? start;
  final bool timeGuessed;
  final EventRepeat? repeat;

  factory EventDraft.fromJson(Map<String, dynamic> j) {
    final title = j['title'], start = j['start_time'];
    return EventDraft(
      title: title is String ? title : '',
      start: start is String ? DateTime.tryParse(start)?.toLocal() : null,
      timeGuessed: j['time_guessed'] == true,
      repeat: EventRepeat.fromJson(j['repeat']),
    );
  }
}
