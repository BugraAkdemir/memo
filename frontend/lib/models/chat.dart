/// Chat message model — mirrors Go `sessions.ChatMessage`
class ChatMessage {
  final String role;
  final String content;
  final String? thinking;
  final String? imagePath;
  final String? filePath;
  final String timestamp;
  final String sentAt;
  final List<dynamic>? agentEvents;
  // How many memories were retrieved and injected into the prompt for the
  // turn that produced this (assistant) message — 0 means either memory
  // was off or nothing relevant enough came back. Mirrors Go
  // sessions.ChatMessage.MemoryUsed.
  final int memoryUsed;
  final String routeProvider;
  final String routeModel;
  final int tokens;
  final double durationSecs;
  final double tokensPerSecond;

  const ChatMessage({
    required this.role,
    required this.content,
    this.thinking,
    this.imagePath,
    this.filePath,
    required this.timestamp,
    this.sentAt = '',
    this.agentEvents,
    this.memoryUsed = 0,
    this.routeProvider = '',
    this.routeModel = '',
    this.tokens = 0,
    this.durationSecs = 0.0,
    this.tokensPerSecond = 0.0,
  });

  factory ChatMessage.fromJson(Map<String, dynamic> json) => ChatMessage(
        role: json['role'] as String? ?? '',
        content: json['content'] as String? ?? '',
        thinking: json['thinking'] as String?,
        imagePath: json['image_path'] as String?,
        filePath: json['file_path'] as String?,
        timestamp: json['timestamp'] as String? ?? '',
        sentAt: json['sent_at'] as String? ?? '',
        agentEvents: json['agent_events'] as List<dynamic>?,
        memoryUsed: json['memory_used'] as int? ?? 0,
    routeProvider: json['route_provider'] as String? ?? '',
    routeModel: json['route_model'] as String? ?? '',
    tokens: (json['tokens'] as num?)?.toInt() ?? 0,
    durationSecs: (json['duration_secs'] as num?)?.toDouble() ?? 0.0,
    tokensPerSecond: (json['tokens_per_second'] as num?)?.toDouble() ?? 0.0,
  );

  Map<String, dynamic> toJson() => {
        'role': role,
        'content': content,
        if (thinking != null) 'thinking': thinking,
        if (imagePath != null) 'image_path': imagePath,
        if (filePath != null) 'file_path': filePath,
        'timestamp': timestamp,
        if (sentAt.isNotEmpty) 'sent_at': sentAt,
        if (agentEvents != null) 'agent_events': agentEvents,
        if (memoryUsed > 0) 'memory_used': memoryUsed,
    if (routeModel.isNotEmpty) 'route_model': routeModel,
    if (routeProvider.isNotEmpty) 'route_provider': routeProvider,
    if (tokens > 0) 'tokens': tokens,
    if (durationSecs > 0) 'duration_secs': durationSecs,
    if (tokensPerSecond > 0) 'tokens_per_second': tokensPerSecond,
      };

  bool get isUser => role == 'user';
  bool get isAssistant => role == 'assistant';
  bool get hasImage => imagePath != null && imagePath!.isNotEmpty;
  bool get hasFile => filePath != null && filePath!.isNotEmpty;
  bool get hasThinking => thinking != null && thinking!.isNotEmpty;
}

/// Generation metrics attached to the terminal SSE chunk (mirrors Go `api.MessageStats`).
class MessageStats {
  final int completionTokens;
  final double totalDuration;
  final double tokensPerSecond;

  const MessageStats({
    this.completionTokens = 0,
    this.totalDuration = 0.0,
    this.tokensPerSecond = 0.0,
  });

  factory MessageStats.fromJson(Map<String, dynamic> json) => MessageStats(
        completionTokens: (json['completion_tokens'] as num?)?.toInt() ?? 0,
        totalDuration: (json['total_duration'] as num?)?.toDouble() ?? 0.0,
        tokensPerSecond: (json['tokens_per_second'] as num?)?.toDouble() ?? 0.0,
      );
}

/// A single chunk from the SSE stream, may contain content and/or thinking.
class StreamChunk {
  final String content;
  final String? thinking;
  final String? finishReason;
  final MessageStats? stats;

  /// The last chunk of the turn. A stream that ends without it broke off.
  final bool done;

  const StreamChunk({
    required this.content,
    this.thinking,
    this.finishReason,
    this.stats,
    this.done = false,
  });

  factory StreamChunk.fromJson(Map<String, dynamic> json) => StreamChunk(
        content: json['content'] as String? ?? '',
        thinking: json['thinking'] as String?,
        finishReason: json['finish_reason'] as String?,
        stats: json['stats'] is Map<String, dynamic>
            ? MessageStats.fromJson(json['stats'] as Map<String, dynamic>)
            : null,
        done: json['done'] == true,
      );
}

/// Chat session info — mirrors Go `sessions.SessionInfo`
class ChatSession {
  final String id;
  final String title;
  final String createdAt;
  final String updatedAt;
  final int msgCount;
  final String? projectPath;

  const ChatSession({
    required this.id,
    required this.title,
    required this.createdAt,
    required this.updatedAt,
    required this.msgCount,
    this.projectPath,
  });

  bool get isAgentChat => projectPath != null && projectPath!.isNotEmpty;

  factory ChatSession.fromJson(Map<String, dynamic> json) => ChatSession(
        id: json['id'] as String? ?? '',
        title: json['title'] as String? ?? 'New Chat',
        createdAt: json['created_at'] as String? ?? '',
        updatedAt: json['updated_at'] as String? ?? '',
        msgCount: json['msg_count'] as int? ?? 0,
        projectPath: json['project_path'] as String?,
      );
}

/// A routing status marker; never part of the assistant's answer text.
class ModelRoute {
  final String provider;
  final String model;
  const ModelRoute(this.provider, this.model);
  factory ModelRoute.fromJson(Map<String, dynamic> json) =>
      ModelRoute(json['provider'] as String? ?? '', json['model'] as String? ?? '');
}
