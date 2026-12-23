// Memo's MCP server: other agents (Claude Code, Codex, Antigravity…) use
// Memo's tools with a per-client token. Mirrors /api/mcp/* in
// internal/webserver/handlers_mcp.go; tokens never come back after creation.

class McpClientInfo {
  final String id;
  final String name;
  final List<String> groups;

  /// 'general' or 'all'; only means something with the memory group.
  final String memoryScope;
  final DateTime? createdAt;

  const McpClientInfo({
    required this.id,
    required this.name,
    required this.groups,
    required this.memoryScope,
    this.createdAt,
  });

  factory McpClientInfo.fromJson(Map<String, dynamic> j) => McpClientInfo(
    id: j['id'] as String? ?? '',
    name: j['name'] as String? ?? '',
    groups: (j['groups'] as List?)?.cast<String>() ?? const [],
    // Anything else (older clients carry 'none' or nothing) is the general
    // memory for the backend, so it is here too.
    memoryScope: j['memory_scope'] == 'all' ? 'all' : 'general',
    createdAt: DateTime.tryParse(j['created_at'] as String? ?? ''),
  );
}

class McpStatus {
  final bool enabled;
  final List<McpClientInfo> clients;
  final List<String> groups;
  final String url;

  const McpStatus({required this.enabled, required this.clients, required this.groups, required this.url});

  factory McpStatus.fromJson(Map<String, dynamic> j) => McpStatus(
    enabled: j['enabled'] as bool? ?? false,
    clients: ((j['clients'] as List?) ?? const [])
        .map((e) => McpClientInfo.fromJson(e as Map<String, dynamic>))
        .toList(),
    groups: (j['groups'] as List?)?.cast<String>() ?? const [],
    url: j['url'] as String? ?? '',
  );
}

/// A newly created client together with its one-time token.
class McpCreatedClient {
  final McpClientInfo client;
  final String token;
  final String url;

  const McpCreatedClient({required this.client, required this.token, required this.url});

  factory McpCreatedClient.fromJson(Map<String, dynamic> j) => McpCreatedClient(
    client: McpClientInfo.fromJson((j['client'] as Map?)?.cast<String, dynamic>() ?? const {}),
    token: j['token'] as String? ?? '',
    url: j['url'] as String? ?? '',
  );
}

/// One argument of a waiting call, in readable form ([name] is the tool's
/// argument name: to, subject, body…). [cut] characters are missing from the
/// end of [value].
class McpApprovalField {
  final String name;
  final String value;
  final int cut;

  const McpApprovalField({required this.name, required this.value, this.cut = 0});

  factory McpApprovalField.fromJson(Map<String, dynamic> j) => McpApprovalField(
    name: j['name'] is String ? j['name'] as String : '',
    value: j['value'] is String ? j['value'] as String : '',
    cut: j['cut'] is num ? (j['cut'] as num).toInt() : 0,
  );
}

/// An MCP call (actions group) waiting for the user's answer.
class McpApproval {
  final String id;
  final String client;
  final String tool;

  /// The whole question as text, for calls without [fields].
  final String message;

  /// The arguments, who the call goes to first.
  final List<McpApprovalField> fields;

  /// Seconds the call still waits, counted when the list was read.
  final int? expiresIn;

  const McpApproval({
    required this.id,
    required this.client,
    required this.tool,
    required this.message,
    this.fields = const [],
    this.expiresIn,
  });

  factory McpApproval.fromJson(Map<String, dynamic> j) => McpApproval(
    id: j['id'] as String? ?? '',
    client: j['client'] as String? ?? '',
    tool: j['tool'] as String? ?? '',
    message: j['message'] as String? ?? '',
    fields: j['fields'] is List
        ? (j['fields'] as List).whereType<Map<String, dynamic>>().map(McpApprovalField.fromJson).toList()
        : const [],
    expiresIn: j['expires_in'] is num ? (j['expires_in'] as num).toInt() : null,
  );
}
