/// What the digital twin has to tell the person now. Mirrors Go
/// `app.reminderState`.
class TwinReminders {
  /// The newest unread briefing or meeting note, null when there is none.
  final Map<String, dynamic>? briefing;

  /// Promises whose date has come and whose reminder is still open.
  final List<Map<String, dynamic>> promises;

  const TwinReminders({this.briefing, this.promises = const []});

  factory TwinReminders.fromJson(Map<String, dynamic> json) => TwinReminders(
        briefing: json['briefing'] is Map
            ? Map<String, dynamic>.from(json['briefing'] as Map)
            : null,
        promises: [
          if (json['promises'] is List)
            for (final p in json['promises'] as List)
              if (p is Map) Map<String, dynamic>.from(p),
        ],
      );
}
