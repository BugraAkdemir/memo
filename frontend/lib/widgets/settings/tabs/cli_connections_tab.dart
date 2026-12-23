import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/l10n.dart';
import '../../../core/theme.dart';
import '../../../models/provider_config.dart';
import '../../../providers/chat_provider.dart';
import '../../../providers/provider_provider.dart';
import '../../../core/friendly_error.dart';
import '../../model_sources_card.dart';

/// Settings → CLI Connections. Checks whether each coding agent (claude, codex)
/// is installed and on PATH, and has a switch that shows it in the chats' model
/// list. Looking at the page never switches one on: these agents change files and
/// run commands without asking. Separate from Providers, which manages the API
/// providers the user configures by hand.
class CLIConnectionsTab extends ConsumerStatefulWidget {
  /// Opens another way to get a model; without it the comparison is not shown.
  final ValueChanged<ModelSource>? onOpenSource;
  const CLIConnectionsTab({super.key, this.onOpenSource});

  @override
  ConsumerState<CLIConnectionsTab> createState() => _CLIConnectionsTabState();
}

class _CLIConnectionsTabState extends ConsumerState<CLIConnectionsTab> {
  final Map<String, Map<String, dynamic>?> _status = {};
  final Set<String> _checking = {};
  final Set<String> _switching = {};

  /// Why the last turn of a switch failed, per agent.
  final Map<String, String> _switchErrors = {};

  static const _clis = [
    ('claude-code-cli', 'Claude Code'),
    ('codex-cli', 'Codex'),
  ];

  @override
  void initState() {
    super.initState();
    // Auto-check on open — previously required a manual tap every time the
    // tab was reopened, which read as "it forgot" when it was really just
    // never asked again.
    for (final (type, _) in _clis) {
      _check(type);
    }
  }

  Future<void> _check(String cliType) async {
    setState(() => _checking.add(cliType));
    try {
      final res = await ref.read(apiClientProvider).getCLIStatus(cliType);
      if (mounted) setState(() => _status[cliType] = res);
    } catch (e) {
      if (mounted) setState(() => _status[cliType] = {'error': FriendlyError.describeGeneric(e)});
    } finally {
      if (mounted) setState(() => _checking.remove(cliType));
    }
  }

  /// Shows cliType in the chats' model list, or takes it out again. There is no
  /// key and no model to fill in; an entry that exists keeps its settings.
  Future<void> _setInUse(String cliType, bool on) async {
    if (_switching.contains(cliType)) return;
    setState(() {
      _switching.add(cliType);
      _switchErrors.remove(cliType);
    });
    try {
      final api = ref.read(apiClientProvider);
      final entries = (await api.getProviders()).where((p) => p.type == cliType);
      for (final p in entries) {
        if (p.enabled != on) await api.updateProvider(p.copyWith(enabled: on));
      }
      if (on && entries.isEmpty) {
        await api.updateProvider(ProviderConfig(
          type: cliType,
          name: ProviderDefaults.displayNames[cliType] ?? cliType,
          model: ProviderDefaults.defaultModels[cliType] ?? cliType,
          enabled: true,
        ));
      }
      await ref.read(providerListProvider.notifier).refresh();
    } catch (e) {
      if (mounted) {
        setState(() => _switchErrors[cliType] = FriendlyError.describeGeneric(e));
      }
    } finally {
      if (mounted) setState(() => _switching.remove(cliType));
    }
  }

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    final providers = ref.watch(providerListProvider).valueOrNull;
    return ListView(
      padding: const EdgeInsets.all(32),
      children: [
        Text(
          L10n.t('tab_cli_connections'),
          style: TextStyle(fontSize: 18, fontWeight: FontWeight.w700, color: theme.textMain),
        ),
        const SizedBox(height: 8),
        Text(
          L10n.t('cli_connections_desc'),
          style: TextStyle(fontSize: 13, height: 1.45, color: theme.textDim),
        ),
        const SizedBox(height: 24),
        if (widget.onOpenSource != null) ...[
          ModelSourcesCard(
            current: ModelSource.cliAgent,
            onOpen: widget.onOpenSource!,
          ),
          const SizedBox(height: 24),
        ],
        for (final (type, label) in _clis) ...[
          _CLIRow(
            label: label,
            status: _status[type],
            checking: _checking.contains(type),
            onCheck: () => _check(type),
            inUse: providers?.any((p) => p.type == type && p.enabled),
            onUse: _switching.contains(type) ? null : (on) => _setInUse(type, on),
            useError: _switchErrors[type],
          ),
          const SizedBox(height: 12),
        ],
      ],
    );
  }
}

class _CLIRow extends StatelessWidget {
  final String label;
  final Map<String, dynamic>? status;
  final bool checking;
  final VoidCallback onCheck;

  /// In the chats' model list; null while the list is not known.
  final bool? inUse;
  final ValueChanged<bool>? onUse;
  final String? useError;

  const _CLIRow({
    required this.label,
    required this.status,
    required this.checking,
    required this.onCheck,
    required this.inUse,
    required this.onUse,
    required this.useError,
  });

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    final installed = status?['installed'] as bool? ?? false;
    final version = status?['version'] as String?;
    final binaryName = status?['binary_name'] as String?;

    return Container(
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
        color: theme.bgPanel,
        borderRadius: BorderRadius.circular(10),
        border: Border.all(color: theme.borderSoft),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Icon(Icons.terminal_rounded, size: 18, color: theme.textDim),
              const SizedBox(width: 8),
              Text(label, style: TextStyle(fontWeight: FontWeight.w600, color: theme.textMain)),
              const Spacer(),
              if (checking)
                const SizedBox(width: 14, height: 14, child: CircularProgressIndicator(strokeWidth: 2))
              else if (status != null)
                Icon(
                  installed ? Icons.check_circle_rounded : Icons.error_outline_rounded,
                  size: 18,
                  color: installed ? MemoTheme.green : MemoTheme.red,
                ),
            ],
          ),
          const SizedBox(height: 8),
          if (status == null)
            Text(L10n.t('cli_connections_not_checked'), style: TextStyle(fontSize: 12, color: theme.textDim))
          else if (installed) ...[
            Text(
              L10n.t('cli_connections_installed', {'version': version ?? '?'}),
              style: TextStyle(fontSize: 12, color: MemoTheme.green),
            ),
          ] else
            Text(
              L10n.t('cli_connections_not_found', {'bin': binaryName ?? ''}),
              style: TextStyle(fontSize: 12, color: MemoTheme.red),
            ),
          // One that is on can be switched off even when it is not found.
          if (inUse != null && (installed || inUse!))
            // Its own Material: the box around it has a colour of its own.
            Material(
              type: MaterialType.transparency,
              child: SwitchListTile.adaptive(
                contentPadding: EdgeInsets.zero,
                title: Text(
                  L10n.t('cli_connections_use'),
                  style: TextStyle(fontSize: 13, color: theme.textMain),
                ),
                subtitle: Text(
                  L10n.t('cli_connections_use_desc'),
                  style: TextStyle(fontSize: 12, height: 1.35, color: theme.textDim),
                ),
                value: inUse!,
                onChanged: onUse,
              ),
            ),
          if (useError != null)
            Text(useError!, style: TextStyle(fontSize: 12, color: MemoTheme.red)),
          const SizedBox(height: 10),
          FilledButton.tonalIcon(
            onPressed: checking ? null : onCheck,
            icon: const Icon(Icons.refresh_rounded, size: 16),
            label: Text(L10n.t('cli_connections_check_btn')),
          ),
        ],
      ),
    );
  }
}
