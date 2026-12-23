class AgentEvent {
  final String type;
  final String? requestId;
  final String? toolName;
  // Kept as `dynamic`: the backend sends this field as either a JSON-encoded
  // String or an already-decoded Map depending on the event source, and
  // call sites (see permission_dialog.dart) branch on `is String` / `is Map`
  // to handle both shapes. A single concrete type would not fit both cases.
  final dynamic args;
  final String? result;
  final String? error;
  final String? dangerLevel;
  final int? durationMs;
  final String? content;
  final String? preview;

  // Set on permission_request only.
  /// Folder the tool works in.
  final String? cwd;
  /// Why it is asked about: 'outside' (leaves the project), 'destructive' or
  /// 'opaque'; [riskDetail] is the path or command that stood out.
  final String? risk;
  final String? riskDetail;
  /// What "always allow" covers: 'command', 'tool', or null when not offered.
  final String? remember;
  /// How long the question waits before the agent goes on without an answer.
  final int? waitSecs;

  const AgentEvent({
    required this.type,
    this.requestId,
    this.toolName,
    this.args,
    this.result,
    this.error,
    this.dangerLevel,
    this.durationMs,
    this.content,
    this.preview,
    this.cwd,
    this.risk,
    this.riskDetail,
    this.remember,
    this.waitSecs,
  });

  factory AgentEvent.fromJson(Map<String, dynamic> json) => AgentEvent(
        type: json['type'] as String? ?? 'unknown',
        requestId: json['request_id'] as String?,
        toolName: json['tool'] as String?,
        args: json['args'],
        result: json['result'] as String?,
        error: json['error'] as String?,
        dangerLevel: json['danger_level'] as String?,
        durationMs: json['duration_ms'] as int?,
        content: json['content'] as String?,
        preview: json['preview'] as String?,
        cwd: json['cwd'] as String?,
        risk: json['risk'] as String?,
        riskDetail: json['risk_detail'] as String?,
        remember: json['remember'] as String?,
        waitSecs: json['wait_secs'] as int?,
      );

  Map<String, dynamic> toJson() => {
        'type': type,
        if (requestId != null) 'request_id': requestId,
        if (toolName != null) 'tool': toolName,
        if (args != null) 'args': args,
        if (result != null) 'result': result,
        if (error != null) 'error': error,
        if (dangerLevel != null) 'danger_level': dangerLevel,
        if (durationMs != null) 'duration_ms': durationMs,
        if (content != null) 'content': content,
        if (preview != null) 'preview': preview,
        if (cwd != null) 'cwd': cwd,
        if (risk != null) 'risk': risk,
        if (riskDetail != null) 'risk_detail': riskDetail,
        if (remember != null) 'remember': remember,
        if (waitSecs != null) 'wait_secs': waitSecs,
      };
}

class AgentPermission {
  final String id;
  final String toolName;
  final String argsHash;
  final String policy;
  final String createdAt;
  final String updatedAt;
  /// The command the rule is about; empty for a whole tool.
  final String command;
  /// Project folder the rule counts in; empty in rules from older versions,
  /// which count everywhere.
  final String project;

  const AgentPermission({
    required this.id,
    required this.toolName,
    required this.argsHash,
    required this.policy,
    required this.createdAt,
    required this.updatedAt,
    this.command = '',
    this.project = '',
  });

  factory AgentPermission.fromJson(Map<String, dynamic> json) => AgentPermission(
        id: json['id'] as String? ?? '',
        toolName: json['tool_name'] as String? ?? '',
        argsHash: json['args_hash'] as String? ?? '',
        policy: json['policy'] as String? ?? '',
        createdAt: json['created_at'] as String? ?? '',
        updatedAt: json['updated_at'] as String? ?? '',
        command: json['command'] as String? ?? '',
        project: json['project'] as String? ?? '',
      );

  Map<String, dynamic> toJson() => {
        'id': id,
        'tool_name': toolName,
        'args_hash': argsHash,
        'policy': policy,
        'created_at': createdAt,
        'updated_at': updatedAt,
        if (command.isNotEmpty) 'command': command,
        if (project.isNotEmpty) 'project': project,
      };
}

/// The last file change the agent made in a chat: what an undo takes back.
class AgentUndoInfo {
  final String id;

  /// Path inside the project, or the full path.
  final String name;

  /// 'modify', 'create' or 'delete'.
  final String action;

  /// The file is not as the agent left it any more.
  final bool changedSince;

  /// After an undo that kept both: where the earlier version is.
  final String keptAs;

  const AgentUndoInfo({
    required this.id,
    required this.name,
    required this.action,
    this.changedSince = false,
    this.keptAs = '',
  });

  factory AgentUndoInfo.fromJson(Map<String, dynamic> json) => AgentUndoInfo(
        id: json['id'] as String? ?? '',
        name: json['name'] as String? ?? '',
        action: json['action'] as String? ?? '',
        changedSince: json['changed_since'] as bool? ?? false,
        keptAs: json['kept_as'] as String? ?? '',
      );
}
