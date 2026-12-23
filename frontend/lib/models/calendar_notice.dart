/// What a message did to the calendar, or what Memo asks before it changes
/// anything. Mirrors Go `calendar.Notice`.
class CalendarNotice {
  final String id;

  /// added, removed, suggest_add or suggest_remove.
  final String kind;

  /// Who wrote the message; empty when it was the person themselves.
  final String who;

  /// A suggested event overlaps something already on the calendar.
  final bool conflict;
  final List<CalendarNoticeEvent> events;

  const CalendarNotice({
    required this.id,
    required this.kind,
    this.who = '',
    this.conflict = false,
    this.events = const [],
  });

  factory CalendarNotice.fromJson(Map<String, dynamic> json) {
    final events = json['events'];
    return CalendarNotice(
      id: json['id'] is String ? json['id'] as String : '',
      kind: json['kind'] is String ? json['kind'] as String : '',
      who: json['who'] is String ? json['who'] as String : '',
      conflict: json['conflict'] == true,
      events: [
        if (events is List)
          for (final e in events)
            if (e is Map<String, dynamic>) CalendarNoticeEvent.fromJson(e),
      ],
    );
  }
}

class CalendarNoticeEvent {
  final String id;
  final String title;
  final DateTime? start;

  const CalendarNoticeEvent({required this.id, required this.title, this.start});

  factory CalendarNoticeEvent.fromJson(Map<String, dynamic> json) => CalendarNoticeEvent(
        id: json['id'] is String ? json['id'] as String : '',
        title: json['title'] is String ? json['title'] as String : '',
        start: json['start_time'] is String
            ? DateTime.tryParse(json['start_time'] as String)?.toLocal()
            : null,
      );

  /// "Meeting · 24.12.2026 14:00"
  String get label {
    final s = start;
    if (s == null) return title;
    String two(int n) => n.toString().padLeft(2, '0');
    return '$title · ${two(s.day)}.${two(s.month)}.${s.year} ${two(s.hour)}:${two(s.minute)}';
  }
}
