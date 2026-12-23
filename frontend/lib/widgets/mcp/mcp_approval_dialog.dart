import 'dart:async';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';

import '../../core/api_client.dart';
import '../../core/friendly_error.dart';
import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/mcp.dart';

/// Asks the user about one waiting MCP call: who it goes to first, then the
/// text, with the time that is left. Answers the call itself and stays open
/// until the answer has arrived, so "approved" is never said about a call
/// that has expired.
///
/// Pops true (approved), false (denied) or null (it no longer waited).
class McpApprovalDialog extends StatefulWidget {
  final McpApproval approval;
  final MemoApiClient api;

  const McpApprovalDialog({super.key, required this.approval, required this.api});

  @override
  State<McpApprovalDialog> createState() => _McpApprovalDialogState();
}

class _McpApprovalDialogState extends State<McpApprovalDialog> {
  Timer? _timer;
  int _ticks = 0;
  bool _busy = false;
  String? _error;

  /// Why the call cannot be answered any more (an L10n key).
  String? _ended;

  int? get _left {
    final all = widget.approval.expiresIn;
    return all == null ? null : (all - _ticks).clamp(0, all);
  }

  @override
  void initState() {
    super.initState();
    _timer = Timer.periodic(const Duration(seconds: 1), (_) => _tick());
  }

  @override
  void dispose() {
    _timer?.cancel();
    super.dispose();
  }

  void _tick() {
    if (!mounted || _ended != null) return;
    setState(() => _ticks++);
    if (_busy) return;
    if (_left == 0) {
      _end('mcp_approval_expired');
    } else if (_ticks % 3 == 0) {
      _checkStillWaiting();
    }
  }

  /// The agent may have given up, or another device may have answered.
  Future<void> _checkStillWaiting() async {
    try {
      final waiting = await widget.api.getMcpApprovals();
      if (!mounted || _busy || _ended != null) return;
      if (!waiting.any((a) => a.id == widget.approval.id)) _end('mcp_approval_gone');
    } catch (_) {
      // Backend not reachable right now; answering will say so.
    }
  }

  void _end(String why) {
    _timer?.cancel();
    setState(() {
      _busy = false;
      _error = null;
      _ended = why;
    });
  }

  Future<void> _answer(bool approve) async {
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      await widget.api.resolveMcpApproval(widget.approval.id, approve: approve);
      if (mounted) Navigator.pop(context, approve);
    } catch (e) {
      if (!mounted) return;
      final status = e is DioException ? e.response?.statusCode : null;
      if (status == 410 || status == 404) {
        _end('mcp_approval_expired');
      } else if (status == 409) {
        _end('mcp_approval_gone');
      } else {
        setState(() {
          _busy = false;
          _error = FriendlyError.describeGeneric(e);
        });
      }
    }
  }

  static String _labelOf(String prefix, String name) {
    final key = '${prefix}_$name';
    final label = L10n.t(key);
    return label == key ? name : label;
  }

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    final ap = widget.approval;
    final left = _left;
    return PopScope(
      canPop: _ended != null,
      child: AlertDialog(
        icon: const Icon(Icons.shield_outlined),
        title: Text(L10n.t('mcp_approval_title', {'client': ap.client})),
        content: SizedBox(
          width: 560,
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(
                _labelOf('mcp_approval_tool', ap.tool),
                style: TextStyle(fontWeight: FontWeight.w600, color: theme.textMain),
              ),
              const SizedBox(height: 10),
              Flexible(
                child: SingleChildScrollView(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: ap.fields.isEmpty
                        ? [SelectableText(ap.message)]
                        : [for (final f in ap.fields) _field(theme, f)],
                  ),
                ),
              ),
              const SizedBox(height: 10),
              if (_ended != null)
                Text(
                  L10n.t(_ended!),
                  style: TextStyle(fontWeight: FontWeight.w600, color: MemoTheme.warningOrange),
                )
              else ...[
                Text(L10n.t('mcp_approval_warning'), style: TextStyle(fontSize: 12, color: theme.textMuted)),
                if (left != null)
                  Text(
                    L10n.t('mcp_approval_left', {'s': '$left'}),
                    style: TextStyle(fontSize: 12, color: left <= 15 ? MemoTheme.warningOrange : theme.textDim),
                  ),
              ],
              if (_error != null)
                Padding(
                  padding: const EdgeInsets.only(top: 8),
                  child: Text(_error!, style: TextStyle(color: MemoTheme.red)),
                ),
            ],
          ),
        ),
        actions: _ended != null
            ? [FilledButton(onPressed: () => Navigator.pop(context), child: Text(L10n.t('mcp_approval_close')))]
            : [
                TextButton(
                  onPressed: _busy ? null : () => _answer(false),
                  child: Text(L10n.t('mcp_approval_deny')),
                ),
                FilledButton(
                  onPressed: _busy ? null : () => _answer(true),
                  child: Text(L10n.t('mcp_approval_allow')),
                ),
              ],
      ),
    );
  }

  Widget _field(ThemeColors theme, McpApprovalField f) {
    final isText = const {'body', 'text', 'description'}.contains(f.name);
    final value = SelectableText(f.value, style: TextStyle(color: theme.textMain));
    return Padding(
      padding: const EdgeInsets.only(bottom: 10),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            _labelOf('mcp_approval_field', f.name),
            style: TextStyle(fontSize: 12, color: theme.textDim),
          ),
          const SizedBox(height: 2),
          if (isText)
            Container(
              width: double.infinity,
              padding: const EdgeInsets.all(10),
              decoration: BoxDecoration(
                color: theme.bgElement,
                borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
                border: Border.all(color: theme.borderSoft),
              ),
              child: value,
            )
          else
            value,
          if (f.cut > 0)
            Padding(
              padding: const EdgeInsets.only(top: 4),
              child: Text(
                L10n.t('mcp_approval_cut', {'n': '${f.cut}'}),
                style: TextStyle(fontSize: 12, color: MemoTheme.warningOrange),
              ),
            ),
        ],
      ),
    );
  }
}
