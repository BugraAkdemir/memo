import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/mcp.dart';
import '../../providers/chat_provider.dart';

/// Shows the user MCP calls that wait for their answer in Memo — the
/// "actions" group (send mail, send a message) from clients that cannot ask
/// in their own UI. The backend has no push channel to the app, so this
/// polls: the switch every 30 s, the queue every 3 s only while MCP is on.
/// A call nobody answers is refused by the backend after two minutes.
class McpApprovalWatcher extends ConsumerStatefulWidget {
  final Widget child;
  const McpApprovalWatcher({super.key, required this.child});

  @override
  ConsumerState<McpApprovalWatcher> createState() => _McpApprovalWatcherState();
}

class _McpApprovalWatcherState extends ConsumerState<McpApprovalWatcher> {
  Timer? _timer;
  int _tick = 0;
  bool _enabled = false;
  bool _dialogOpen = false;
  final _seen = <String>{};

  @override
  void initState() {
    super.initState();
    _timer = Timer.periodic(const Duration(seconds: 3), (_) => _poll());
  }

  @override
  void dispose() {
    _timer?.cancel();
    super.dispose();
  }

  Future<void> _poll() async {
    if (!mounted || _dialogOpen) return;
    final api = ref.read(apiClientProvider);
    try {
      if (_tick++ % 10 == 0) _enabled = (await api.getMcpStatus()).enabled;
      if (!_enabled) return;
      final pending = await api.getMcpApprovals();
      final next = pending.where((a) => !_seen.contains(a.id)).firstOrNull;
      if (next == null || !mounted) return;
      _seen.add(next.id);
      await _ask(next);
    } catch (_) {
      // Backend restarting or MCP unavailable: try again on the next tick.
    }
  }

  Future<void> _ask(McpApproval ap) async {
    _dialogOpen = true;
    try {
      final approve = await showDialog<bool>(
        context: context,
        barrierDismissible: false,
        builder: (ctx) => AlertDialog(
          icon: const Icon(Icons.shield_outlined),
          title: Text(L10n.t('mcp_approval_title', {'client': ap.client})),
          content: SizedBox(
            width: 560,
            child: SingleChildScrollView(
              child: SelectableText(ap.message, style: const TextStyle(fontFamily: MemoTheme.monoFont, fontSize: 12)),
            ),
          ),
          actions: [
            TextButton(onPressed: () => Navigator.pop(ctx, false), child: Text(L10n.t('mcp_approval_deny'))),
            FilledButton(onPressed: () => Navigator.pop(ctx, true), child: Text(L10n.t('mcp_approval_allow'))),
          ],
        ),
      );
      await ref.read(apiClientProvider).resolveMcpApproval(ap.id, approve: approve ?? false);
    } catch (_) {
      // Already timed out on the backend: nothing left to answer.
    } finally {
      _dialogOpen = false;
    }
  }

  @override
  Widget build(BuildContext context) => widget.child;
}
