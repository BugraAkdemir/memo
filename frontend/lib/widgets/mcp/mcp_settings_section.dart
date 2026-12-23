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

/// Settings › Developer › MCP: lets other agents (Claude Code, Codex,
/// Antigravity…) use Memo's tools. See docs/plans/PLAN_mcp_server.md.
class McpSettingsSection extends ConsumerStatefulWidget {
  const McpSettingsSection({super.key});

  @override
  ConsumerState<McpSettingsSection> createState() => _McpSettingsSectionState();
}

class _McpSettingsSectionState extends ConsumerState<McpSettingsSection> {
  late Future<McpStatus> _status;

  @override
  void initState() {
    super.initState();
    _status = ref.read(apiClientProvider).getMcpStatus();
  }

  void _reload() {
    final next = ref.read(apiClientProvider).getMcpStatus();
    setState(() {
      _status = next;
    });
  }

  void _showError(Object e) {
    if (!mounted) return;
    ScaffoldMessenger.of(
      context,
    ).showSnackBar(SnackBar(content: Text(L10n.t('mcp_error', {'e': FriendlyError.describeGeneric(e)}))));
  }

  Future<void> _setEnabled(bool v) async {
    try {
      await ref.read(apiClientProvider).setMcpEnabled(v);
    } catch (e) {
      _showError(e);
    }
    _reload();
  }

  Future<void> _delete(McpClientInfo c) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(L10n.t('mcp_delete_title')),
        content: Text(L10n.t('mcp_delete_body', {'name': c.name})),
        actions: [
          TextButton(onPressed: () => Navigator.pop(ctx, false), child: Text(L10n.t('cancel'))),
          FilledButton(onPressed: () => Navigator.pop(ctx, true), child: Text(L10n.t('mcp_delete_confirm'))),
        ],
      ),
    );
    if (ok != true) return;
    try {
      await ref.read(apiClientProvider).deleteMcpClient(c.id);
    } catch (e) {
      _showError(e);
    }
    _reload();
  }

  Future<void> _add() async {
    final created = await showDialog<McpCreatedClient>(context: context, builder: (_) => const _AddClientDialog());
    if (created == null || !mounted) return;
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
        FutureBuilder<McpStatus>(
          future: _status,
          builder: (context, snap) {
            if (snap.hasError) return ErrorRetryLine(error: snap.error!, onRetry: _reload);
            final st = snap.data;
            if (st == null) return const Center(child: CircularProgressIndicator());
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
                      value: st.enabled,
                      onChanged: _setEnabled,
                      title: Text(L10n.t('mcp_enabled_label'), style: TextStyle(color: theme.textMain)),
                      subtitle: Text(L10n.t('mcp_enabled_desc'), style: TextStyle(fontSize: 12, color: theme.textDim)),
                    ),
                    const SizedBox(height: 8),
                    Text(L10n.t('mcp_endpoint_label'), style: TextStyle(fontSize: 12, color: theme.textDim)),
                    const SizedBox(height: 6),
                    copyableValueBox(context, st.url, monospace: true),
                    const SizedBox(height: 6),
                    Text(L10n.t('mcp_stdio_hint'), style: TextStyle(fontSize: 12, color: theme.textDim)),
                    const SizedBox(height: 16),
                    Row(
                      children: [
                        Expanded(
                          child: Text(
                            L10n.t('mcp_clients_title'),
                            style: TextStyle(fontWeight: FontWeight.w600, color: theme.textMain),
                          ),
                        ),
                        FilledButton.icon(
                          onPressed: _add,
                          icon: const Icon(Icons.add_rounded, size: 18),
                          label: Text(L10n.t('mcp_add_client')),
                        ),
                      ],
                    ),
                    const SizedBox(height: 8),
                    if (st.clients.isEmpty)
                      Text(L10n.t('mcp_no_clients'), style: TextStyle(fontSize: 13, color: theme.textDim)),
                    for (final c in st.clients) _ClientRow(client: c, onDelete: () => _delete(c)),
                  ],
                ),
              ),
            );
          },
        ),
      ],
    );
  }
}

class _ClientRow extends StatelessWidget {
  final McpClientInfo client;
  final VoidCallback onDelete;
  const _ClientRow({required this.client, required this.onDelete});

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
              ],
            ),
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

class _AddClientDialog extends ConsumerStatefulWidget {
  const _AddClientDialog();

  @override
  ConsumerState<_AddClientDialog> createState() => _AddClientDialogState();
}

class _AddClientDialogState extends ConsumerState<_AddClientDialog> {
  final _name = TextEditingController();
  final _groups = {...mcpDefaultGroups};
  String _memory = 'general';
  bool _busy = false;
  String? _error;

  @override
  void dispose() {
    _name.dispose();
    super.dispose();
  }

  Future<void> _create() async {
    if (_name.text.trim().isEmpty) {
      setState(() => _error = L10n.t('mcp_name_required'));
      return;
    }
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final created = await ref
          .read(apiClientProvider)
          .createMcpClient(
            name: _name.text.trim(),
            groups: mcpGroupOrder.where(_groups.contains).toList(),
            memoryScope: _memory,
          );
      if (mounted) Navigator.pop(context, created);
    } catch (e) {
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
      title: Text(L10n.t('mcp_add_client')),
      content: SizedBox(
        width: 520,
        child: SingleChildScrollView(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            mainAxisSize: MainAxisSize.min,
            children: [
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
              for (final g in mcpGroupOrder)
                CheckboxListTile(
                  contentPadding: EdgeInsets.zero,
                  dense: true,
                  value: _groups.contains(g),
                  onChanged: (v) => setState(() => v == true ? _groups.add(g) : _groups.remove(g)),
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
          onPressed: _busy || _groups.isEmpty ? null : _create,
          child: Text(L10n.t('mcp_create')),
        ),
      ],
    );
  }
}

/// Shows the new client's token — once — with ready-to-paste setup for
/// each agent (formats checked in PLAN_mcp_server.md §6).
class _TokenDialog extends StatelessWidget {
  final McpCreatedClient created;
  const _TokenDialog({required this.created});

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    final url = created.url;
    final token = created.token;
    final snippets = <String, String>{
      'Claude Code': 'claude mcp add --transport http memo $url --header "Authorization: Bearer $token"',
      'Codex (~/.codex/config.toml)':
          '[mcp_servers.memo]\ncommand = "memo"\nargs = ["mcp"]\nenv = { MEMO_MCP_TOKEN = "$token" }\nstartup_timeout_sec = 60\ntool_timeout_sec = 120',
      'Antigravity (~/.gemini/config/mcp_config.json)':
          '{"mcpServers": {"memo": {"serverUrl": "$url", "headers": {"Authorization": "Bearer $token"}}}}',
    };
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
              copyableValueBox(context, token, monospace: true),
              for (final e in snippets.entries) ...[
                const SizedBox(height: 14),
                Row(
                  children: [
                    Expanded(
                      child: Text(
                        e.key,
                        style: TextStyle(fontWeight: FontWeight.w600, color: theme.textMain),
                      ),
                    ),
                    IconButton(
                      tooltip: L10n.t('mcp_copy'),
                      icon: const Icon(Icons.copy_rounded, size: 18),
                      onPressed: () => copyAndNotify(context, e.value),
                    ),
                  ],
                ),
                SelectableText(e.value, style: const TextStyle(fontFamily: MemoTheme.monoFont, fontSize: 12)),
              ],
            ],
          ),
        ),
      ),
      actions: [FilledButton(onPressed: () => Navigator.pop(context), child: Text(L10n.t('mcp_done')))],
    );
  }
}
