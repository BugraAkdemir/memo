import '../core/l10n.dart';

/// A calendar event to remind the person of now, from GET /api/calendar/reminders.
class DueReminder {
  const DueReminder({
    required this.id,
    required this.title,
    required this.start,
    required this.minutesLeft,
    this.allDay = false,
  });

  final String id;
  final String title;

  /// The start time as the backend wrote it; it goes back with the answer.
  final String start;

  /// Negative once the event has begun.
  final int minutesLeft;
  final bool allDay;

  static DueReminder? fromJson(Map<String, dynamic> json) {
    final id = json['id'], start = json['start_time'], left = json['minutes_left'];
    if (id is! String || id.isEmpty || start is! String || DateTime.tryParse(start) == null) {
      return null;
    }
    final title = json['title'];
    return DueReminder(
      id: id,
      title: title is String ? title : '',
      start: start,
      minutesLeft: left is num ? left.toInt() : 0,
      allDay: json['all_day'] == true,
    );
  }

  /// An event moved to another time is another reminder.
  String get key => '$id@$start';

  /// "In 20 min · 14:30".
  String get when {
    if (allDay) return L10n.t('reminder_today');
    final at = DateTime.parse(start).toLocal();
    final time =
        '${at.hour.toString().padLeft(2, '0')}:${at.minute.toString().padLeft(2, '0')}';
    if (minutesLeft > 0) return L10n.t('reminder_in_min', {'n': '$minutesLeft', 'time': time});
    if (minutesLeft > -2) return L10n.t('reminder_now', {'time': time});
    return L10n.t('reminder_began', {'time': time});
  }
}
