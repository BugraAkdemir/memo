import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/friendly_error.dart';
import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/mcp.dart';
import '../../providers/chat_provider.dart';
import '../../screens/developer_screen.dart' show copyAndNotify, copyableValueBox, sectionLabel;
import '../error_retry.dart';

/// Tool groups a client can be given, in display order. The first four are
/// the backend's defaults (mcpserver.DefaultGroups); the rest are opt-in.
/// The old 'memory_write' is not offered: 'memory' reads and writes.
const mcpGroupOrder = [
  'web', 'memory', 'calendar', 'skills', //
  'dev', 'mail', 'messages', 'contacts', 'media', 'ask', 'actions', 'settings',
];
const mcpDefaultGroups = {'web', 'memory', 'calendar', 'skills'};

/// What a client with [groups] and [scope] reaches of the user's memory, in
/// words. This is what the backend enforces (mcpserver.resolveMemoryAccess).
String mcpMemoryInWords(Iterable<String> groups, String scope) {
  if (!groups.contains('memory')) {
    // The old separate write permission: memory_save and nothing else.
    return L10n.t(groups.contains('memory_write') ? 'mcp_reach_write' : 'mcp_reach_none');
  }
  return L10n.t(scope == 'all' ? 'mcp_reach_all' : 'mcp_reach_general');
}

/// When a client last used Memo, in words.
String mcpLastUsedInWords(DateTime? at, {DateTime? now}) {
  if (at == null) return L10n.t('mcp_used_never');
  final since = (now ?? DateTime.now()).difference(at);
  if (since.inMinutes < 1) return L10n.t('mcp_used_now');
  if (since.inHours < 1) return L10n.t('mcp_used_minutes', {'n': '${since.inMinutes}'});
  if (since.inDays < 1) return L10n.t('mcp_used_hours', {'n': '${since.inHours}'});
  return L10n.t('mcp_used_days', {'n': '${since.inDays}'});
}

typedef _McpView = ({McpStatus status, McpAgents? agents});

/// Developer › Connect your agents: lets coding agents (Claude Code, Codex,
/// Cursor…) use Memo's tools. See docs/MCP.md.
class McpSettingsSection extends ConsumerStatefulWidget {
  const McpSettingsSection({super.key});

  @override
  ConsumerState<McpSettingsSection> createState() => _McpSettingsSectionState();
}

class _McpSettingsSectionState extends ConsumerState<McpSettingsSection> {
  late Future<_McpView> _view;

  /// The agent that is being connected or disconnected right now.
  String? _busyAgent;

  @override
  void initState() {
    super.initState();
    _view = _load();
  }

  Future<_McpView> _load() async {
    final api = ref.read(apiClientProvider);
    final status = await api.getMcpStatus();
    McpAgents? agents;
    try {
      agents = await api.getMcpAgents();
    } catch (_) {
      // An older backend: the clients below still work.
    }
    return (status: status, agents: agents);
  }

  void _reload() {
    if (!mounted) return;
    final next = _load();
    setState(() {
      _view = next;
    });
  }

  void _say(String text) {
    if (!mounted) return;
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(text)));
  }

  void _showError(Object e) => _say(L10n.t('mcp_error', {'e': FriendlyError.describeGeneric(e)}));

  Future<void> _setEnabled(bool v) async {
    try {
      await ref.read(apiClientProvider).setMcpEnabled(v);
    } catch (e) {
      _showError(e);
    }
    _reload();
  }

  Future<void> _connect(McpAgent a) async {
    setState(() => _busyAgent = a.agent);
    McpConnected? done;
    try {
      done = await ref.read(apiClientProvider).connectMcpAgent(a.agent);
    } catch (e) {
      _showError(e);
    }
    if (!mounted) return;
    setState(() => _busyAgent = null);
    _reload();
    if (done == null) return;
    final manual = done.manual;
    if (manual == null) {
      _say(L10n.t('mcp_agent_connected', {'name': a.label}));
      return;
    }
    await showDialog<void>(
      context: context,
      builder: (_) => _ManualDialog(snippet: manual),
    );
  }

  Future<void> _disconnect(McpAgent a) async {
    if (!await _confirm('mcp_disconnect_title', 'mcp_disconnect_body', 'mcp_agent_disconnect', a.label)) return;
    if (!mounted) return;
    setState(() => _busyAgent = a.agent);
    try {
      await ref.read(apiClientProvider).disconnectMcpAgent(a.agent);
      if (a.manual) _say(L10n.t('mcp_agent_manual_left', {'name': a.label}));
    } catch (e) {
      _showError(e);
    }
    if (!mounted) return;
    setState(() => _busyAgent = null);
    _reload();
  }

  Future<bool> _confirm(String title, String body, String yes, String name) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(L10n.t(title)),
        content: Text(L10n.t(body, {'name': name})),
        actions: [
          TextButton(onPressed: () => Navigator.pop(ctx, false), child: Text(L10n.t('cancel'))),
          FilledButton(onPressed: () => Navigator.pop(ctx, true), child: Text(L10n.t(yes))),
        ],
      ),
    );
    return ok == true;
  }

  Future<void> _delete(McpClientInfo c) async {
    if (!await _confirm('mcp_delete_title', 'mcp_delete_body', 'mcp_delete_confirm', c.name)) return;
    if (!mounted) return;
    try {
      await ref.read(apiClientProvider).deleteMcpClient(c.id);
    } catch (e) {
      _showError(e);
    }
    _reload();
  }

  Future<void> _edit(McpClientInfo c, String name) async {
    final saved = await showDialog<Object>(
      context: context,
      builder: (_) => _ClientDialog(client: c, title: name),
    );
    if (saved != null) _reload();
  }

  Future<void> _add() async {
    final created = await showDialog<Object>(context: context, builder: (_) => const _ClientDialog());
    if (created is! McpCreatedClient || !mounted) return;
    _reload();
    await showDialog<void>(
      context: context,
      builder: (_) => _TokenDialog(created: created),
    );
  }

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        sectionLabel(context, L10n.t('mcp_section_title')),
        const SizedBox(height: 8),
        Text(L10n.t('mcp_section_desc'), style: TextStyle(fontSize: 13, color: theme.textMuted)),
        const SizedBox(height: 12),
        FutureBuilder<_McpView>(
          future: _view,
          builder: (context, snap) {
            if (snap.hasError) return ErrorRetryLine(error: snap.error!, onRetry: _reload);
            final view = snap.data;
            if (view == null) return const Center(child: CircularProgressIndicator());
            final agents = view.agents;
            return Container(
              width: double.infinity,
              decoration: BoxDecoration(
                color: theme.bgElement,
                borderRadius: BorderRadius.circular(10),
                border: Border.all(color: theme.borderSoft),
              ),
              padding: const EdgeInsets.all(14),
              // The list tiles paint on the nearest Material; without this
              // one the panel's own background would hide their ink.
              child: Material(
                type: MaterialType.transparency,
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    SwitchListTile(
                      contentPadding: EdgeInsets.zero,
                      value: view.status.enabled,
                      onChanged: _setEnabled,
                      title: Text(L10n.t('mcp_enabled_label'), style: TextStyle(color: theme.textMain)),
                      subtitle: Text(L10n.t('mcp_enabled_desc'), style: TextStyle(fontSize: 12, color: theme.textDim)),
                    ),
                    if (agents != null) ..._agents(theme, view.status, agents),
                    ..._others(theme, view),
                  ],
                ),
              ),
            );
          },
        ),
      ],
    );
  }

  List<Widget> _agents(ThemeColors theme, McpStatus status, McpAgents agents) {
    if (!agents.local) {
      return [
        const SizedBox(height: 12),
        Text(L10n.t('mcp_agents_elsewhere'), style: TextStyle(fontSize: 13, color: theme.textMuted)),
      ];
    }
    return [
      const SizedBox(height: 12),
      _title(theme, 'mcp_agents_title'),
      if (agents.agents.isEmpty)
        Padding(
          padding: const EdgeInsets.only(top: 6),
          child: Text(L10n.t('mcp_agents_none'), style: TextStyle(fontSize: 13, color: theme.textDim)),
        ),
      for (final a in agents.agents)
        _AgentRow(
          agent: a,
          client: status.clients.where((c) => c.id == a.clientId).firstOrNull,
          busy: _busyAgent == a.agent,
          enabled: _busyAgent == null,
          onConnect: () => _connect(a),
          onDisconnect: () => _disconnect(a),
          onEdit: (c) => _edit(c, a.label),
        ),
      const SizedBox(height: 12),
      Text(L10n.t('mcp_setup_hint'), style: TextStyle(fontSize: 12, color: theme.textDim)),
      const SizedBox(height: 6),
      copyableValueBox(context, 'memo mcp setup', monospace: true),
    ];
  }

  /// Clients that belong to no agent above: added by hand, or all of them
  /// when the agents cannot be listed.
  List<Widget> _others(ThemeColors theme, _McpView view) {
    final linked = {
      for (final a in view.agents?.agents ?? const <McpAgent>[])
        if (a.connected) a.clientId,
    };
    final others = view.status.clients.where((c) => !linked.contains(c.id)).toList();
    return [
      const SizedBox(height: 20),
      Wrap(
        spacing: 12,
        runSpacing: 6,
        crossAxisAlignment: WrapCrossAlignment.center,
        children: [
          _title(theme, 'mcp_clients_title'),
          TextButton.icon(
            onPressed: _add,
            icon: const Icon(Icons.add_rounded, size: 18),
            label: Text(L10n.t('mcp_add_client')),
          ),
        ],
      ),
      Text(L10n.t('mcp_clients_desc'), style: TextStyle(fontSize: 12, color: theme.textDim)),
      const SizedBox(height: 6),
      copyableValueBox(context, view.status.url, monospace: true),
      const SizedBox(height: 6),
      Text(L10n.t('mcp_stdio_hint'), style: TextStyle(fontSize: 12, color: theme.textDim)),
      const SizedBox(height: 8),
      if (others.isEmpty)
        Text(L10n.t('mcp_no_clients'), style: TextStyle(fontSize: 13, color: theme.textDim)),
      for (final c in others) _ClientRow(client: c, onEdit: () => _edit(c, c.name), onDelete: () => _delete(c)),
    ];
  }

  Widget _title(ThemeColors theme, String key) => Text(
    L10n.t(key),
    style: TextStyle(fontWeight: FontWeight.w600, color: theme.textMain),
  );
}

/// What a client may do, in words, and when it last did.
class _Rights extends StatelessWidget {
  final McpClientInfo client;
  const _Rights({required this.client});

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        for (final g in client.groups)
          // 'memory' already says that it reads and writes.
          if (g != 'memory_write' || !client.groups.contains('memory'))
            Padding(
              padding: const EdgeInsets.only(bottom: 2),
              child: Text(
                '${L10n.t('mcp_group_${g}_title')}: ${L10n.t('mcp_group_${g}_desc')}',
                style: TextStyle(fontSize: 12, color: theme.textMuted),
              ),
            ),
        const SizedBox(height: 2),
        Text(
          mcpMemoryInWords(client.groups, client.memoryScope),
          style: TextStyle(fontSize: 12, color: theme.textDim),
        ),
        const SizedBox(height: 2),
        Text(mcpLastUsedInWords(client.lastUsedAt), style: TextStyle(fontSize: 12, color: theme.textDim)),
      ],
    );
  }
}

class _AgentRow extends StatelessWidget {
  final McpAgent agent;
  final McpClientInfo? client;
  final bool busy;
  final bool enabled;
  final VoidCallback onConnect;
  final VoidCallback onDisconnect;
  final ValueChanged<McpClientInfo> onEdit;
  const _AgentRow({
    required this.agent,
    required this.client,
    required this.busy,
    required this.enabled,
    required this.onConnect,
    required this.onDisconnect,
    required this.onEdit,
  });

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    final c = client;
    final (icon, color, state) = switch (agent) {
      McpAgent(connected: false) => (Icons.link_off_rounded, theme.textDim, 'mcp_agent_not_connected'),
      McpAgent(broken: true) => (Icons.error_outline_rounded, MemoTheme.warningOrange, 'mcp_agent_broken'),
      McpAgent(manual: true) => (Icons.check_circle_outline_rounded, theme.textMuted, 'mcp_agent_manual'),
      _ => (Icons.check_circle_rounded, MemoTheme.green, 'mcp_agent_ok'),
    };
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 10),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Padding(
            padding: const EdgeInsets.only(top: 1),
            child: Icon(icon, size: 18, color: color),
          ),
          const SizedBox(width: 10),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  agent.label,
                  style: TextStyle(fontWeight: FontWeight.w600, color: theme.textMain),
                ),
                const SizedBox(height: 2),
                Text(L10n.t(state), style: TextStyle(fontSize: 12, color: color)),
                if (agent.connected && c != null) ...[const SizedBox(height: 6), _Rights(client: c)],
                const SizedBox(height: 8),
                Wrap(
                  spacing: 8,
                  runSpacing: 6,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: [
                    if (busy)
                      const SizedBox(width: 18, height: 18, child: CircularProgressIndicator(strokeWidth: 2))
                    else if (!agent.connected)
                      FilledButton(
                        onPressed: enabled ? onConnect : null,
                        child: Text(L10n.t('mcp_agent_connect')),
                      )
                    else ...[
                      if (agent.broken)
                        FilledButton(
                          onPressed: enabled ? onConnect : null,
                          child: Text(L10n.t('mcp_agent_repair')),
                        ),
                      if (c != null)
                        OutlinedButton(
                          onPressed: enabled ? () => onEdit(c) : null,
                          child: Text(L10n.t('mcp_edit')),
                        ),
                      TextButton(
                        onPressed: enabled ? onDisconnect : null,
                        child: Text(L10n.t('mcp_agent_disconnect')),
                      ),
                    ],
                  ],
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}

class _ClientRow extends StatelessWidget {
  final McpClientInfo client;
  final VoidCallback onEdit;
  final VoidCallback onDelete;
  const _ClientRow({required this.client, required this.onEdit, required this.onDelete});

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 6),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  client.name,
                  style: TextStyle(fontWeight: FontWeight.w600, color: theme.textMain),
                ),
                const SizedBox(height: 4),
                _Rights(client: client),
              ],
            ),
          ),
          IconButton(
            tooltip: L10n.t('mcp_edit'),
            icon: Icon(Icons.tune_rounded, color: theme.textMuted),
            onPressed: onEdit,
          ),
          IconButton(
            tooltip: L10n.t('mcp_delete_title'),
            icon: Icon(Icons.delete_outline_rounded, color: theme.textMuted),
            onPressed: onDelete,
          ),
        ],
      ),
    );
  }
}

/// Creates a client, or changes what [client] may do. Pops the created
/// [McpCreatedClient], or true after a change.
class _ClientDialog extends ConsumerStatefulWidget {
  final McpClientInfo? client;

  /// The name in the title when editing.
  final String title;
  const _ClientDialog({this.client, this.title = ''});

  @override
  ConsumerState<_ClientDialog> createState() => _ClientDialogState();
}

class _ClientDialogState extends ConsumerState<_ClientDialog> {
  final _name = TextEditingController();
  late final Set<String> _groups = {...widget.client?.groups ?? mcpDefaultGroups};
  late String _memory = widget.client?.memoryScope ?? 'general';
  bool _busy = false;
  String? _error;

  bool get _editing => widget.client != null;

  @override
  void dispose() {
    _name.dispose();
    super.dispose();
  }

  Future<void> _save() async {
    final client = widget.client;
    if (client == null && _name.text.trim().isEmpty) {
      setState(() => _error = L10n.t('mcp_name_required'));
      return;
    }
    setState(() {
      _busy = true;
      _error = null;
    });
    final api = ref.read(apiClientProvider);
    final groups = [
      ...mcpGroupOrder.where(_groups.contains),
      // An older client's write-only permission; 'memory' includes it.
      if (_groups.contains('memory_write') && !_groups.contains('memory')) 'memory_write',
    ];
    try {
      Object result = true;
      if (client == null) {
        result = await api.createMcpClient(name: _name.text.trim(), groups: groups, memoryScope: _memory);
      } else {
        await api.updateMcpClient(client.id, groups: groups, memoryScope: _memory);
      }
      if (mounted) Navigator.pop(context, result);
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _busy = false;
        _error = FriendlyError.describeGeneric(e);
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    return AlertDialog(
      title: Text(_editing ? L10n.t('mcp_edit_title', {'name': widget.title}) : L10n.t('mcp_add_client')),
      content: SizedBox(
        width: 520,
        child: SingleChildScrollView(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            mainAxisSize: MainAxisSize.min,
            children: [
              if (!_editing) ...[
                TextField(
                  controller: _name,
                  autofocus: true,
                  decoration: InputDecoration(labelText: L10n.t('mcp_name_label'), hintText: L10n.t('mcp_name_hint')),
                ),
                const SizedBox(height: 16),
                Text(
                  L10n.t('mcp_groups_label'),
                  style: TextStyle(fontWeight: FontWeight.w600, color: theme.textMain),
                ),
              ],
              for (final g in mcpGroupOrder)
                CheckboxListTile(
                  contentPadding: EdgeInsets.zero,
                  dense: true,
                  value: _groups.contains(g),
                  onChanged: (v) => setState(() {
                    if (v == true) {
                      _groups.add(g);
                    } else {
                      _groups.remove(g);
                      // An older client's separate write permission goes with it.
                      if (g == 'memory') _groups.remove('memory_write');
                    }
                  }),
                  title: Text(L10n.t('mcp_group_${g}_title')),
                  subtitle: Text(
                    L10n.t('mcp_group_${g}_desc'),
                    style: TextStyle(
                      fontSize: 12,
                      color: mcpDefaultGroups.contains(g) ? theme.textDim : theme.textMuted,
                    ),
                  ),
                ),
              const SizedBox(height: 12),
              if (_groups.contains('memory')) ...[
                Text(
                  L10n.t('mcp_memory_label'),
                  style: TextStyle(fontWeight: FontWeight.w600, color: theme.textMain),
                ),
                const SizedBox(height: 6),
                SegmentedButton<String>(
                  segments: [
                    ButtonSegment(value: 'general', label: Text(L10n.t('mcp_memory_general'))),
                    ButtonSegment(value: 'all', label: Text(L10n.t('mcp_memory_all'))),
                  ],
                  selected: {_memory},
                  onSelectionChanged: (s) => setState(() => _memory = s.first),
                ),
                const SizedBox(height: 6),
              ],
              Text(
                mcpMemoryInWords(_groups, _memory),
                style: TextStyle(fontSize: 12, color: theme.textMain),
              ),
              if (_groups.contains('memory')) ...[
                const SizedBox(height: 4),
                Text(L10n.t('mcp_memory_desc'), style: TextStyle(fontSize: 12, color: theme.textDim)),
              ],
              if (_editing) ...[
                const SizedBox(height: 10),
                Text(L10n.t('mcp_edit_restart'), style: TextStyle(fontSize: 12, color: theme.textMuted)),
              ],
              if (_groups.isEmpty) ...[
                const SizedBox(height: 10),
                Text(L10n.t('mcp_groups_required'), style: TextStyle(color: MemoTheme.warningOrange)),
              ],
              if (_error != null) ...[
                const SizedBox(height: 10),
                Text(_error!, style: TextStyle(color: Theme.of(context).colorScheme.error)),
              ],
            ],
          ),
        ),
      ),
      actions: [
        TextButton(onPressed: _busy ? null : () => Navigator.pop(context), child: Text(L10n.t('cancel'))),
        FilledButton(
          onPressed: _busy || _groups.isEmpty ? null : _save,
          child: Text(L10n.t(_editing ? 'save' : 'mcp_create')),
        ),
      ],
    );
  }
}

/// One setup text with its place and a copy button.
class _SnippetView extends StatelessWidget {
  final McpSnippet snippet;
  const _SnippetView({required this.snippet});

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        const SizedBox(height: 14),
        Row(
          children: [
            Expanded(
              child: Text(
                snippet.label,
                style: TextStyle(fontWeight: FontWeight.w600, color: theme.textMain),
              ),
            ),
            IconButton(
              tooltip: L10n.t('mcp_copy'),
              icon: const Icon(Icons.copy_rounded, size: 18),
              onPressed: () => copyAndNotify(context, snippet.text),
            ),
          ],
        ),
        if (snippet.file.isNotEmpty)
          Padding(
            padding: const EdgeInsets.only(bottom: 4),
            child: SelectableText(snippet.file, style: TextStyle(fontSize: 12, color: theme.textMuted)),
          ),
        SelectableText(snippet.text, style: const TextStyle(fontFamily: MemoTheme.monoFont, fontSize: 12)),
      ],
    );
  }
}

/// Memo could not write the agent's settings: what to add, and where.
class _ManualDialog extends StatelessWidget {
  final McpSnippet snippet;
  const _ManualDialog({required this.snippet});

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    return AlertDialog(
      title: Text(L10n.t('mcp_token_title', {'name': snippet.label})),
      content: SizedBox(
        width: 620,
        child: SingleChildScrollView(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(L10n.t('mcp_manual_body'), style: TextStyle(color: theme.textMuted)),
              _SnippetView(snippet: snippet),
            ],
          ),
        ),
      ),
      actions: [FilledButton(onPressed: () => Navigator.pop(context), child: Text(L10n.t('mcp_done')))],
    );
  }
}

/// Shows the new client's token, once, with ready-to-paste setup for each
/// agent. The texts come from the backend, which knows its own path.
class _TokenDialog extends StatelessWidget {
  final McpCreatedClient created;
  const _TokenDialog({required this.created});

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    return AlertDialog(
      title: Text(L10n.t('mcp_token_title', {'name': created.client.name})),
      content: SizedBox(
        width: 620,
        child: SingleChildScrollView(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(L10n.t('mcp_token_once'), style: TextStyle(color: theme.textMuted)),
              const SizedBox(height: 8),
              copyableValueBox(context, created.token, monospace: true),
              for (final s in created.snippets) _SnippetView(snippet: s),
            ],
          ),
        ),
      ),
      actions: [FilledButton(onPressed: () => Navigator.pop(context), child: Text(L10n.t('mcp_done')))],
    );
  }
}
