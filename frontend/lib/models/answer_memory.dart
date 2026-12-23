/// A memory that went into an answer, as it is now — mirrors Go
/// `webserver.AnswerMemory`.
class AnswerMemory {
  final String id;

  /// 'fact', 'conversation' or 'mail'.
  final String kind;

  /// What it says. Of a memory that is gone only the beginning, or nothing.
  final String text;
  final DateTime? date;

  /// '' (as it was), 'changed', 'gone' or 'unknown' (cannot be read now).
  final String state;

  const AnswerMemory({
    required this.id,
    this.kind = 'conversation',
    this.text = '',
    this.date,
    this.state = '',
  });

  factory AnswerMemory.fromJson(Map<String, dynamic> json) => AnswerMemory(
        id: json['id'] as String? ?? '',
        kind: json['kind'] as String? ?? 'conversation',
        text: json['text'] as String? ?? '',
        date: DateTime.tryParse(json['date'] as String? ?? '')?.toLocal(),
        state: json['state'] as String? ?? '',
      );

  bool get isFact => kind == 'fact';
  bool get isGone => state == 'gone';

  /// Still in the memory, so it can be corrected or forgotten.
  bool get isThere => state.isEmpty || state == 'changed';

  AnswerMemory withState(String state, {required String text}) =>
      AnswerMemory(id: id, kind: kind, text: text, date: date, state: state);
}
