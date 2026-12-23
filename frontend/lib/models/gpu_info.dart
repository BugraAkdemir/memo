/// GPU info — mirrors Go `llama.GPUInfo`
class GPUInfo {
  final String type; // "nvidia", "amd", "metal", "cpu"
  final String name;
  final int vramMb;
  final int recommendedLayers;
  final String description;
  final int ramTotalMb; // total system RAM in MB (0 if unknown)

  const GPUInfo({
    this.type = 'cpu',
    this.name = 'CPU',
    this.vramMb = 0,
    this.recommendedLayers = 0,
    this.description = '',
    this.ramTotalMb = 0,
  });

  factory GPUInfo.fromJson(Map<String, dynamic> json) => GPUInfo(
        type: json['type'] as String? ?? 'cpu',
        name: json['name'] as String? ?? 'CPU',
        vramMb: json['vram_mb'] as int? ?? 0,
        recommendedLayers: json['recommended_layers'] as int? ?? 0,
        description: json['description'] as String? ?? '',
        ramTotalMb: json['ram_total_mb'] as int? ?? 0,
      );

  bool get hasGpu => type != 'cpu';
  bool get isNvidia => type == 'nvidia';
  bool get isAmd => type == 'amd';

  String get vramFormatted {
    if (vramMb >= 1024) {
      return '${(vramMb / 1024).toStringAsFixed(1)} GB';
    }
    return '$vramMb MB';
  }

  String get ramFormatted {
    if (ramTotalMb >= 1024) {
      return '${(ramTotalMb / 1024).toStringAsFixed(0)} GB';
    }
    return '$ramTotalMb MB';
  }
}

/// Server status — mirrors Go `llama.ServerStatus`
class ServerStatus {
  final bool running;
  final String modelPath;
  final String modelName;
  final int port;
  final int pid;
  final GPUInfo gpu;

  /// Name of the chat model that is being loaded, '' when none is.
  final String starting;

  /// Name of the chat model the next message starts, '' when one runs already
  /// or there is none on this computer.
  final String nextModel;

  const ServerStatus({
    this.running = false,
    this.modelPath = '',
    this.modelName = '',
    this.port = 0,
    this.pid = 0,
    this.gpu = const GPUInfo(),
    this.starting = '',
    this.nextModel = '',
  });

  /// Whether a message sent to the local model gets an answer: one runs, one is
  /// loading, or one is started by the message.
  bool get canAnswer =>
      running || starting.isNotEmpty || nextModel.isNotEmpty;

  factory ServerStatus.fromJson(Map<String, dynamic> json) => ServerStatus(
        running: json['running'] as bool? ?? false,
        modelPath: json['model_path'] as String? ?? '',
        modelName: json['model_name'] as String? ?? '',
        port: json['port'] as int? ?? 0,
        pid: json['pid'] as int? ?? 0,
        gpu: json['gpu'] != null
            ? GPUInfo.fromJson(json['gpu'] as Map<String, dynamic>)
            : const GPUInfo(),
        starting: json['starting'] as String? ?? '',
        nextModel: json['next_model'] as String? ?? '',
      );
}

/// Memory search result — mirrors Go `memory.DebugSearchResult`
class MemorySearchResult {
  final String id;
  final String content;
  final double similarity;
  final String timestamp;
  final String userMsg;
  final String assistMsg;
  final String matchType;
  final int importance;
  final String source;
  final String tags;
  final int retrieveCount;

  /// The chat it came from, empty when unknown.
  final String sessionId;

  /// The project it belongs to, empty for the general memory.
  final String projectId;
  final String projectName;

  const MemorySearchResult({
    required this.id,
    required this.content,
    required this.similarity,
    required this.timestamp,
    required this.userMsg,
    required this.assistMsg,
    required this.matchType,
    this.importance = 3,
    this.source = 'conversation',
    this.tags = '',
    this.retrieveCount = 0,
    this.sessionId = '',
    this.projectId = '',
    this.projectName = '',
  });

  /// What to show: the person's words, not the stored transcript of a turn
  /// ("[time] User: …", then "Assistant: …").
  String get text {
    if (userMsg.isNotEmpty) return userMsg;
    final head = RegExp(r'^\[[^\]]*\] User: ').firstMatch(content);
    if (head == null) return content;
    final said = content.substring(head.end);
    final reply = said.lastIndexOf('\nAssistant: ');
    return reply < 0 ? said : said.substring(0, reply);
  }

  factory MemorySearchResult.fromJson(Map<String, dynamic> json) =>
      MemorySearchResult(
        id: json['id'] as String? ?? '',
        content: json['content'] as String? ?? '',
        similarity: (json['similarity'] as num?)?.toDouble() ?? 0.0,
        timestamp: json['timestamp'] as String? ?? '',
        userMsg: json['user_msg'] as String? ?? '',
        assistMsg: json['assist_msg'] as String? ?? '',
        matchType: json['match_type'] as String? ?? '',
        importance: json['importance'] as int? ?? 3,
        source: json['source'] as String? ?? 'conversation',
        tags: json['tags'] as String? ?? '',
        retrieveCount: json['retrieve_count'] as int? ?? 0,
        sessionId: json['session_id'] as String? ?? '',
        projectId: json['project_id'] as String? ?? '',
        projectName: json['project_name'] as String? ?? '',
      );
}

/// One page of GET /api/memory/conversation — the Settings > Memory tab's
/// browsable conversation-history list. [total] is the full matching count
/// regardless of the page size requested, for "load more" / "showing X of
/// Y" decisions.
class ConversationMemoriesPage {
  final List<MemorySearchResult> results;
  final int total;

  const ConversationMemoriesPage({required this.results, required this.total});

  factory ConversationMemoriesPage.fromJson(Map<String, dynamic> json) {
    final raw = json['results'];
    return ConversationMemoriesPage(
      results: raw is List
          ? raw.map((e) => MemorySearchResult.fromJson(e as Map<String, dynamic>)).toList()
          : const [],
      total: (json['total'] as num?)?.toInt() ?? 0,
    );
  }
}

class MemoryStats {
  final int count;
  final int explicitCount;
  final int addedThisWeek;
  final int pendingDeletion;
  // Estimated combined token footprint of every pinned fact (explicitCount
  // rows) — what GetPinnedFacts unconditionally adds to every future
  // system prompt. Same len/3 heuristic Memo's own backend uses elsewhere
  // for context budgeting (internal/truncate.EstimateTokens).
  final int pinnedTokens;
  // Memories saved while no embedding model was running: keyword search finds
  // them, and Memo embeds them in the background once a model is there.
  final int unembedded;
  final List<MemorySearchResult> topRetrieved;

  const MemoryStats({
    required this.count,
    required this.explicitCount,
    required this.addedThisWeek,
    required this.pendingDeletion,
    required this.pinnedTokens,
    this.unembedded = 0,
    required this.topRetrieved,
  });

  factory MemoryStats.fromJson(Map<String, dynamic> json) => MemoryStats(
        count: json['count'] as int? ?? 0,
        explicitCount: json['explicit_count'] as int? ?? 0,
        addedThisWeek: json['added_this_week'] as int? ?? 0,
        pendingDeletion: json['pending_deletion'] as int? ?? 0,
        pinnedTokens: json['pinned_tokens'] as int? ?? 0,
        unembedded: json['unembedded'] as int? ?? 0,
        topRetrieved: json['top_retrieved'] is List
            ? (json['top_retrieved'] as List)
                .map((e) => MemorySearchResult.fromJson(e as Map<String, dynamic>))
                .toList()
            : [],
      );
}
