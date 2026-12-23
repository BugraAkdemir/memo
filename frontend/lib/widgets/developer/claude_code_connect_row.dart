import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/friendly_error.dart';
import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../providers/settings_provider.dart';
import '../error_retry.dart';

/// "Which model should Claude Code use" and, below it, the one-click
/// "connect Claude Code CLI" switch: writes/restores env.ANTHROPIC_BASE_URL,
/// env.ANTHROPIC_API_KEY and the top-level "model" field in the CLI's own
/// ~/.claude/settings.json (see internal/app/claudecodecli.go). Deliberately
/// CLI-only: that settings file belongs to the `claude` binary, not any
/// separate Claude desktop app, which is untouched by this.
///
/// The model comes first because the gateway refuses Claude Code's own
/// default model name: connecting without one broke every claude command.
class ClaudeCodeConnectRow extends ConsumerStatefulWidget {
  final String baseUrl;
  const ClaudeCodeConnectRow({super.key, required this.baseUrl});

  @override
  ConsumerState<ClaudeCodeConnectRow> createState() => _ClaudeCodeConnectRowState();
}

class _ClaudeCodeConnectRowState extends ConsumerState<ClaudeCodeConnectRow> {
  /// The model picked while disconnected; it is sent when the switch goes on.
  String? _picked;
  bool _busy = false;

  Future<void> _set(bool connect, String model) async {
    setState(() => _busy = true);
    try {
      await ref.read(claudeCodeCLIConnectedProvider.notifier).setConnected(
            connect,
            baseUrl: widget.baseUrl,
            model: model,
          );
      _picked = model;
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text(L10n.t('dev_gateway_claude_cli_error', {'e': FriendlyError.describeGeneric(e)}))),
        );
      }
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    final stateAsync = ref.watch(claudeCodeCLIConnectedProvider);
    final modelsAsync = ref.watch(gatewayModelsProvider);

    return stateAsync.when(
      loading: () => const SizedBox(height: 20, child: Center(child: CircularProgressIndicator(strokeWidth: 2))),
      error: (e, _) => ErrorRetryLine(
        error: e,
        onRetry: () => ref.invalidate(claudeCodeCLIConnectedProvider),
      ),
      data: (st) {
        final models = modelsAsync.valueOrNull ?? const [];
        final wanted = st.connected ? st.model : (_picked ?? st.model);
        final model = models.any((m) => m.id == wanted) ? wanted : null;
        return Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Text(
              L10n.t('dev_gateway_claude_cli_model_label'),
              style: TextStyle(fontSize: 12, fontWeight: FontWeight.w600, color: theme.textMain),
            ),
            const SizedBox(height: 4),
            Text(
              L10n.t(st.connected
                  ? 'dev_gateway_claude_cli_model_hint'
                  : 'dev_gateway_claude_cli_model_first_hint'),
              style: TextStyle(fontSize: 11, color: theme.textDim),
            ),
            const SizedBox(height: 8),
            modelsAsync.when(
              loading: () => const SizedBox(height: 20, child: Center(child: CircularProgressIndicator(strokeWidth: 2))),
              error: (e, _) => ErrorRetryLine(
                error: e,
                onRetry: () => ref.invalidate(gatewayModelsProvider),
              ),
              data: (_) => DropdownButtonFormField<String>(
                // Keyed on the server-reported (connected, model) pair so a
                // disconnect/reconnect or a model change made elsewhere resets
                // this field's internal state — DropdownButtonFormField only
                // reads `initialValue` once (on first build), like
                // TextFormField, so a plain widget rebuild wouldn't otherwise
                // pick up a value that changed out from under it.
                key: ValueKey('${st.connected}_${st.model}'),
                initialValue: model,
                isDense: true,
                isExpanded: true,
                style: TextStyle(fontFamily: MemoTheme.monoFont, fontSize: 13, color: theme.textMain),
                decoration: const InputDecoration(
                  isDense: true,
                  contentPadding: EdgeInsets.symmetric(horizontal: 12, vertical: 10),
                ),
                hint: Text(
                  L10n.t('dev_gateway_claude_cli_model_none'),
                  style: TextStyle(fontSize: 13, color: theme.textDim),
                ),
                items: [
                  for (final m in models)
                    DropdownMenuItem(value: m.id, child: Text(m.id, overflow: TextOverflow.ellipsis)),
                ],
                onChanged: _busy
                    ? null
                    : (v) {
                        if (v == null) return;
                        if (st.connected) {
                          _set(true, v);
                        } else {
                          setState(() => _picked = v);
                        }
                      },
              ),
            ),
            const SizedBox(height: 10),
            // Material(transparency) gives this tile its own nearest Material
            // ancestor — the card's decorated Container above it would otherwise
            // hide the tile's background and ink splashes (framework assertion,
            // thrown on every build since this screen lives in AppShell's
            // IndexedStack and is built at startup).
            Material(
              type: MaterialType.transparency,
              child: SwitchListTile(
                title: Text(
                  L10n.t('dev_gateway_claude_cli_connect_label'),
                  style: TextStyle(fontSize: 13, color: theme.textMain),
                ),
                subtitle: Text(
                  L10n.t('dev_gateway_claude_cli_connect_desc'),
                  style: TextStyle(fontSize: 11, color: theme.textDim),
                ),
                value: st.connected,
                onChanged: _busy || (!st.connected && model == null)
                    ? null
                    : (v) => _set(v, st.connected ? st.model : model ?? ''),
                dense: true,
                contentPadding: EdgeInsets.zero,
                activeThumbColor: MemoTheme.accent,
                inactiveThumbColor: theme.textDim,
                inactiveTrackColor: theme.bgHover,
                trackOutlineColor: WidgetStateProperty.all(theme.borderHover),
              ),
            ),
          ],
        );
      },
    );
  }
}
