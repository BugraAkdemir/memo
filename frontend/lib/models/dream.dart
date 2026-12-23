/// Result of a manual Dream run (POST /api/memory/dream/run).
class DreamRunResult {
  final bool ran;
  final int before;
  final int after;

  /// The model's answer could not be used, so nothing was changed.
  final bool unusable;

  const DreamRunResult({
    required this.ran,
    required this.before,
    required this.after,
    this.unusable = false,
  });

  factory DreamRunResult.fromJson(Map<String, dynamic> json) {
    return DreamRunResult(
      ran: json['ran'] as bool? ?? false,
      before: (json['before'] as num?)?.toInt() ?? 0,
      after: (json['after'] as num?)?.toInt() ?? 0,
      unusable: json['unusable'] as bool? ?? false,
    );
  }
}

/// One merge of a [TidyRun]: the lines that left and the one that replaced
/// them.
class TidyChange {
  final List<String> from;
  final String into;

  const TidyChange({required this.from, required this.into});

  factory TidyChange.fromJson(Map<String, dynamic> json) {
    final raw = json['from'];
    return TidyChange(
      from: raw is List ? raw.whereType<String>().toList() : const [],
      into: json['into'] as String? ?? '',
    );
  }
}

/// One background run that merged memories and can still be undone
/// (GET /api/memory/dream/runs).
class TidyRun {
  final String id;
  final String at;
  final List<TidyChange> changes;

  const TidyRun({required this.id, required this.at, required this.changes});

  factory TidyRun.fromJson(Map<String, dynamic> json) {
    final raw = json['changes'];
    return TidyRun(
      id: json['id'] as String? ?? '',
      at: json['at'] as String? ?? '',
      changes: raw is List
          ? raw
                .whereType<Map<String, dynamic>>()
                .map(TidyChange.fromJson)
                .toList()
          : const [],
    );
  }
}
