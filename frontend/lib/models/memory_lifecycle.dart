/// One row of "Recently deleted" (GET /api/memory/deleted).
class DeletedMemory {
  final String id;
  final String content;
  final String userMsg;
  final String deletedAt;

  /// Why it left: user, notes, replaced, dream, merged or stale.
  final String reason;

  /// The text that took its place, empty when nothing did.
  final String replacedBy;

  const DeletedMemory({
    required this.id,
    required this.content,
    this.userMsg = '',
    this.deletedAt = '',
    this.reason = '',
    this.replacedBy = '',
  });

  /// What the person said, without the bookkeeping of a stored chat turn.
  String get text => userMsg.isNotEmpty ? userMsg : content;

  factory DeletedMemory.fromJson(Map<String, dynamic> json) => DeletedMemory(
        id: json['id'] as String? ?? '',
        content: json['content'] as String? ?? '',
        userMsg: json['user_msg'] as String? ?? '',
        deletedAt: json['deleted_at'] as String? ?? '',
        reason: json['reason'] as String? ?? '',
        replacedBy: json['replaced_by'] as String? ?? '',
      );
}

/// A page of [DeletedMemory]; [total] counts all of them.
class DeletedMemoriesPage {
  final List<DeletedMemory> results;
  final int total;

  const DeletedMemoriesPage({this.results = const [], this.total = 0});

  factory DeletedMemoriesPage.fromJson(Map<String, dynamic> json) {
    final raw = json['results'];
    return DeletedMemoriesPage(
      results: raw is List
          ? raw
              .whereType<Map<String, dynamic>>()
              .map(DeletedMemory.fromJson)
              .toList()
          : const [],
      total: (json['total'] as num?)?.toInt() ?? 0,
    );
  }
}

/// What Memo keeps of one chat (GET /api/memory/from-chat).
class ChatMemories {
  final int facts;
  final int messages;

  const ChatMemories({this.facts = 0, this.messages = 0});

  bool get isEmpty => facts == 0 && messages == 0;

  factory ChatMemories.fromJson(Map<String, dynamic> json) => ChatMemories(
        facts: (json['facts'] as num?)?.toInt() ?? 0,
        messages: (json['messages'] as num?)?.toInt() ?? 0,
      );
}

/// Where a "/remember" went, or why nothing was saved.
class RememberResult {
  final bool saved;

  /// The project whose memory it went into, empty for the general memory.
  final String project;

  /// "memory_off" or "no_project" when nothing was saved.
  final String reason;

  const RememberResult({
    required this.saved,
    this.project = '',
    this.reason = '',
  });

  factory RememberResult.fromJson(Map<String, dynamic> json) => RememberResult(
        saved: json['ok'] == true,
        project: json['project'] as String? ?? '',
        reason: json['reason'] as String? ?? '',
      );
}

/// What became of the memories of an imported file.
class MemoryImportResult {
  final int imported;

  /// Already here.
  final int skipped;

  /// Not usable.
  final int failed;

  const MemoryImportResult({
    this.imported = 0,
    this.skipped = 0,
    this.failed = 0,
  });

  factory MemoryImportResult.fromJson(Map<String, dynamic> json) =>
      MemoryImportResult(
        imported: (json['imported'] as num?)?.toInt() ?? 0,
        skipped: (json['skipped'] as num?)?.toInt() ?? 0,
        failed: (json['failed'] as num?)?.toInt() ?? 0,
      );
}

/// A stored RFC 3339 time as a short local date and time, the raw text when it
/// cannot be read.
String memoryDate(String raw) {
  final t = DateTime.tryParse(raw)?.toLocal();
  if (t == null) return raw;
  String two(int n) => n.toString().padLeft(2, '0');
  return '${two(t.day)}.${two(t.month)}.${t.year} ${two(t.hour)}:${two(t.minute)}';
}
