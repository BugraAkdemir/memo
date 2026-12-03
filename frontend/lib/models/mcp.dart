// Memo's MCP server: other agents (Claude Code, Codex, Antigravity…) use
// Memo's tools with a per-client token. Mirrors /api/mcp/* in
// internal/webserver/handlers_mcp.go; tokens never come back after creation.

class McpClientInfo {
  final String id;
  final String name;
  final List<String> groups;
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
    memoryScope: j['memory_scope'] as String? ?? 'none',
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

/// An MCP call (actions group) waiting for the user's answer.
class McpApproval {
  final String id;
  final String client;
  final String tool;
  final String message;

  const McpApproval({required this.id, required this.client, required this.tool, required this.message});

  factory McpApproval.fromJson(Map<String, dynamic> j) => McpApproval(
    id: j['id'] as String? ?? '',
    client: j['client'] as String? ?? '',
    tool: j['tool'] as String? ?? '',
    message: j['message'] as String? ?? '',
  );
}
