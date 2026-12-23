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

  /// Null for a client that never called a tool.
  final DateTime? lastUsedAt;

  const McpClientInfo({
    required this.id,
    required this.name,
    required this.groups,
    required this.memoryScope,
    this.createdAt,
    this.lastUsedAt,
  });

  factory McpClientInfo.fromJson(Map<String, dynamic> j) => McpClientInfo(
    id: j['id'] as String? ?? '',
    name: j['name'] as String? ?? '',
    groups: (j['groups'] as List?)?.cast<String>() ?? const [],
    // Anything else (older clients carry 'none' or nothing) is the general
    // memory for the backend, so it is here too.
    memoryScope: j['memory_scope'] == 'all' ? 'all' : 'general',
    createdAt: DateTime.tryParse(j['created_at'] as String? ?? ''),
    lastUsedAt: j['last_used_at'] is String ? DateTime.tryParse(j['last_used_at'] as String) : null,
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

/// A coding agent (Claude Code, Codex, Cursor…) on the computer Memo runs on.
class McpAgent {
  final String agent;
  final String label;
  final bool connected;

  /// The user added Memo to the agent's settings by hand.
  final bool manual;
  final String clientId;

  /// Connected, but its settings or its permission were removed elsewhere.
  final bool broken;

  const McpAgent({
    required this.agent,
    required this.label,
    this.connected = false,
    this.manual = false,
    this.clientId = '',
    this.broken = false,
  });

  factory McpAgent.fromJson(Map<String, dynamic> j) => McpAgent(
    agent: j['agent'] is String ? j['agent'] as String : '',
    label: j['label'] is String ? j['label'] as String : '',
    connected: j['connected'] == true,
    manual: j['manual'] == true,
    clientId: j['client_id'] is String ? j['client_id'] as String : '',
    broken: j['problem'] is String && (j['problem'] as String).isNotEmpty,
  );
}

/// [local] is false when this app talks to a Memo on another computer:
/// agents can only be connected there.
class McpAgents {
  final bool local;
  final List<McpAgent> agents;

  const McpAgents({required this.local, required this.agents});

  factory McpAgents.fromJson(Map<String, dynamic> j) => McpAgents(
    local: j['local'] == true,
    agents: j['agents'] is List
        ? (j['agents'] as List).whereType<Map<String, dynamic>>().map(McpAgent.fromJson).toList()
        : const [],
  );
}

/// Setup text to paste for one agent; [file] is where it goes, empty for a
/// command.
class McpSnippet {
  final String label;
  final String file;
  final String text;

  const McpSnippet({required this.label, this.file = '', required this.text});

  factory McpSnippet.fromJson(Map<String, dynamic> j) => McpSnippet(
    label: j['label'] is String ? j['label'] as String : '',
    file: j['file'] is String ? j['file'] as String : '',
    text: j['text'] is String ? j['text'] as String : '',
  );
}

/// What connecting an agent did. [manual] is set when Memo could not write
/// the agent's settings and the user has to add the text.
class McpConnected {
  final String label;
  final McpSnippet? manual;

  const McpConnected({required this.label, this.manual});

  factory McpConnected.fromJson(Map<String, dynamic> j) {
    final label = j['label'] is String ? j['label'] as String : '';
    final m = j['manual'];
    return McpConnected(
      label: label,
      manual: m is Map<String, dynamic>
          ? McpSnippet(
              label: label,
              file: m['file'] is String ? m['file'] as String : '',
              text: m['snippet'] is String ? m['snippet'] as String : '',
            )
          : null,
    );
  }
}

/// A newly created client together with its one-time token.
class McpCreatedClient {
  final McpClientInfo client;
  final String token;
  final String url;
  final List<McpSnippet> snippets;

  const McpCreatedClient({required this.client, required this.token, required this.url, this.snippets = const []});

  factory McpCreatedClient.fromJson(Map<String, dynamic> j) => McpCreatedClient(
    client: McpClientInfo.fromJson((j['client'] as Map?)?.cast<String, dynamic>() ?? const {}),
    token: j['token'] as String? ?? '',
    url: j['url'] as String? ?? '',
    snippets: j['snippets'] is List
        ? (j['snippets'] as List).whereType<Map<String, dynamic>>().map(McpSnippet.fromJson).toList()
        : const [],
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
