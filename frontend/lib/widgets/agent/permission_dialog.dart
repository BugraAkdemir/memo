import 'dart:async';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/agent.dart';
import '../../providers/agent_provider.dart';
import '../../providers/chat_provider.dart';
import '../../utils/tool_names.dart';
import '../../core/friendly_error.dart';
import 'communication_preview.dart';
import 'permission_details.dart';

class PermissionDialog extends ConsumerStatefulWidget {
  final AgentEvent event;

  const PermissionDialog({super.key, required this.event});

  @override
  ConsumerState<PermissionDialog> createState() => _PermissionDialogState();
}

class _PermissionDialogState extends ConsumerState<PermissionDialog>
    with WidgetsBindingObserver {
  // The backend decides how long a question waits: the event says how long
  // while nobody is known to look at it, and telling it that the question is on
  // screen prolongs that (its answer is the new time left). The countdown must
  // follow the backend: when the two disagreed, people answered a question it
  // had already given up on.
  late DateTime _deadline = DateTime.now()
      .add(Duration(seconds: widget.event.waitSecs ?? 60));

  int get _secondsLeft {
    final left = _deadline.difference(DateTime.now()).inMilliseconds;
    return left <= 0 ? 0 : (left / 1000).ceil();
  }

  Timer? _countdownTimer;
  Timer? _staleCheckTimer;
  bool _staleScheduled = false;
  bool _submitting = false;
  bool _always = false;
  bool _writingReason = false;
  final _reason = TextEditingController();
  String? _error;
  final DateTime _openedAt = DateTime.now();

  // Hard floor: never auto-dismiss within the first 2s of being shown, no
  // matter what isSendingProvider reads. The permission_request event and the
  // isSendingProvider=true write travel on different providers and can be
  // observed out of order on the first frame; without this floor a stale
  // "false" read there closed the dialog before the user's eyes could even
  // land on it ("izin penceresi neden hemen gidiyor").
  static const Duration _minVisible = Duration(seconds: 2);

  // A not-sending signal (either the live isSendingProvider true->false
  // transition or an already-false first build) only closes this dialog if it
  // is STILL not-sending ~1.8s later. isSendingProvider genuinely dips to
  // false for a frame at an agentic tool-round boundary — the exact moment
  // create_task_md / start_self_driving_task raise their permission request —
  // and an un-debounced pop flash-closed the live dialog before the user
  // could answer, while the backend was still waiting
  // (BUG-PERM1, reproduced live). A resume to sending cancels the pending
  // check.
  void _scheduleStaleCheck() {
    _staleScheduled = true;
    _staleCheckTimer?.cancel();
    final elapsed = DateTime.now().difference(_openedAt);
    final delay = elapsed >= _minVisible
        ? const Duration(milliseconds: 1800)
        : (_minVisible - elapsed) + const Duration(milliseconds: 1800);
    _staleCheckTimer = Timer(delay, () {
      if (mounted &&
          !_submitting &&
          !ref.read(chatBusyProvider) &&
          widget.event.requestId != null) {
        _close();
      }
    });
  }

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    unawaited(_tellSeen());
    final id = widget.event.requestId;
    if (id != null) openPermissionRequests.add(id);
    _countdownTimer = Timer.periodic(const Duration(seconds: 1), (_) {
      if (!mounted) return;
      if (_secondsLeft <= 0) {
        // The backend stopped waiting by itself: the agent was told that nobody
        // answered and goes on without this step. Nothing is sent, because a
        // refusal would be something the person never said.
        if (!_submitting) {
          _countdownTimer?.cancel();
          _close();
        }
        return;
      }
      setState(() {});
    });
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.resumed) unawaited(_tellSeen());
  }

  /// Says that the question is in front of somebody (or behind a hidden window),
  /// so that it waits longer. Best effort: an older backend has no such call and
  /// keeps its short wait, which the countdown then shows.
  Future<void> _tellSeen() async {
    final id = widget.event.requestId;
    if (id == null) return;
    final lifecycle = WidgetsBinding.instance.lifecycleState;
    final visible = lifecycle == null ||
        lifecycle == AppLifecycleState.resumed ||
        lifecycle == AppLifecycleState.inactive;
    try {
      final left = await ref
          .read(apiClientProvider)
          .agentPermissionSeen(id, visible: visible);
      if (!mounted || left == null) return;
      setState(() => _deadline = DateTime.now().add(Duration(seconds: left)));
    } catch (e) {
      debugPrint('permission_dialog: could not prolong the question: $e');
    }
  }

  /// Closes this dialog, also when a newer question lies on top of it.
  void _close() {
    final route = ModalRoute.of(context);
    if (route == null || route.isCurrent) {
      Navigator.of(context).pop();
    } else {
      Navigator.of(context).removeRoute(route);
    }
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    _countdownTimer?.cancel();
    _staleCheckTimer?.cancel();
    _reason.dispose();
    openPermissionRequests.remove(widget.event.requestId);
    super.dispose();
  }

  Future<void> _submit(String policy, {String reason = ''}) async {
    if (widget.event.requestId == null) {
      if (mounted) _close();
      return;
    }

    setState(() {
      _submitting = true;
      _error = null;
    });
    try {
      await ref.read(apiClientProvider).handleAgentPermission(
            widget.event.requestId!,
            policy,
            reason: reason,
          );
      if (mounted) _close();
    } catch (e) {
      // Don't pop on failure — the backend never learned the decision, and
      // its tool call is still blocked waiting for one. Popping here would
      // make the dialog vanish as if everything went fine while the agent
      // stays stuck until its own timeout. Leave the dialog open so the
      // user can see the error and retry.
      if (mounted) {
        setState(() {
          _submitting = false;
          _error = L10n.t('permission_send_failed', {'e': FriendlyError.describeGeneric(e)});
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    // chatBusyProvider (isSendingProvider, or a turn that goes on without us)
    // covers every way this dialog's underlying turn can end without the user
    // answering: the explicit Stop button, switching to a different chat
    // (ActiveChatIdNotifier.switchTo calls detachStream() before switching;
    // the question is asked again when the chat is opened), natural
    // completion, or an error — all of them flip it to false. Once that has really happened the backend has given up on
    // this requestId (context cancellation) or moved on, so leaving the
    // dialog up would only let the user answer a request that no longer
    // exists (BUG-L1). But isSendingProvider ALSO dips to false for a single
    // frame at an agentic tool-round boundary — the exact moment
    // create_task_md / start_self_driving_task raise their permission
    // request — so both the live true->false transition and an already-false
    // first build route through _scheduleStaleCheck()'s ~1.8s debounce
    // instead of popping immediately (BUG-PERM1). A resume to sending
    // cancels the pending check; an in-flight submit suppresses it.
    ref.listen<bool>(chatBusyProvider, (prev, next) {
      if (!next && !_submitting && mounted) {
        _scheduleStaleCheck();
      } else if (next) {
        _staleCheckTimer?.cancel();
      }
    });
    if (!ref.read(chatBusyProvider) && !_submitting && !_staleScheduled) {
      _scheduleStaleCheck();
    }

    final event = widget.event;
    final toolName = ToolNames.displayName(event.toolName);
    final toolIcon = ToolNames.icon(event.toolName);
    final left = _secondsLeft;
    final timerLabel = '${left ~/ 60}:${(left % 60).toString().padLeft(2, '0')}';
    final isCommunication = const {
      'mail_send',
      'mail_save_draft',
      'whatsapp_send',
      'telegram_send',
    }.contains(event.toolName);
    final warning = _warning(event);
    final lasting = _lasting(event);

    return AlertDialog(
      title: Row(
        children: [
          Icon(toolIcon, size: 20, color: MemoTheme.accent),
          const SizedBox(width: 8),
          Expanded(child: Text(L10n.t('permission_required'))),
        ],
      ),
      content: SizedBox(
        width: 560,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              if (warning != null) _notice(Icons.warning_amber_rounded, warning),
              Text(
                L10n.t('permission_wants_tool', {'tool': toolName}),
                style: const TextStyle(fontSize: 14, fontWeight: FontWeight.w500),
              ),
              if (isCommunication)
                CommunicationPreview(event: event)
              else
                PermissionDetails(event: event),
              if (lasting != null && !_writingReason)
                CheckboxListTile(
                  value: _always,
                  onChanged: _submitting
                      ? null
                      : (v) => setState(() => _always = v ?? false),
                  controlAffinity: ListTileControlAffinity.leading,
                  contentPadding: const EdgeInsets.only(top: 8),
                  dense: true,
                  title: Text(lasting.label),
                  subtitle: lasting.policy == 'allow_forever'
                      ? Text(L10n.t('permission_always_hint'))
                      : null,
                ),
              if (_writingReason)
                Padding(
                  padding: const EdgeInsets.only(top: 14),
                  child: TextField(
                    controller: _reason,
                    autofocus: true,
                    enabled: !_submitting,
                    minLines: 1,
                    maxLines: 4,
                    maxLength: 500,
                    decoration: InputDecoration(
                      hintText: L10n.t('permission_reason_hint'),
                    ),
                  ),
                ),
              Padding(
                padding: const EdgeInsets.only(top: 10),
                child: Text(
                  L10n.t('permission_auto_deny_timer', {'time': timerLabel}),
                  style: TextStyle(
                    fontSize: 11.5,
                    color: MemoTheme.of(context).textDim,
                  ),
                ),
              ),
              if (_error != null)
                Padding(
                  padding: const EdgeInsets.only(top: 10),
                  child: Row(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Icon(Icons.error_outline, size: 16, color: MemoTheme.red),
                      const SizedBox(width: 6),
                      Expanded(
                        child: Text(
                          _error!,
                          style: TextStyle(fontSize: 12, color: MemoTheme.red),
                        ),
                      ),
                    ],
                  ),
                ),
            ],
          ),
        ),
      ),
      actions: _writingReason ? _reasonActions() : _answerActions(lasting?.policy),
    );
  }

  /// One sentence about why this call deserves a closer look, or null.
  String? _warning(AgentEvent event) {
    final detail = {'detail': event.riskDetail ?? ''};
    switch (event.risk) {
      case 'outside':
        return L10n.t('permission_risk_outside', detail);
      case 'destructive':
        return L10n.t('permission_risk_destructive', detail);
      case 'opaque':
        return L10n.t('permission_risk_opaque', detail);
    }
    // An ordinary command says what it does by itself; a warning on every
    // "npm test" only teaches people to ignore it.
    if (event.dangerLevel == 'dangerous' && event.toolName != 'run_command') {
      return L10n.t('permission_warning');
    }
    return null;
  }

  /// The answer that lasts longer than this one call, when there is one.
  ({String label, String policy})? _lasting(AgentEvent event) {
    if (event.requestId == null) return null;
    switch (event.remember) {
      case 'command':
        return (label: L10n.t('permission_always_command'), policy: 'allow_forever');
      case 'tool':
        return (label: L10n.t('permission_always_tool'), policy: 'allow_forever');
    }
    if (event.dangerLevel == 'dangerous') return null;
    return (label: L10n.t('permission_session_tool'), policy: 'allow_session');
  }

  Widget _notice(IconData icon, String text) => Container(
        padding: const EdgeInsets.all(8),
        margin: const EdgeInsets.only(bottom: 12),
        decoration: BoxDecoration(
          color: MemoTheme.red.withValues(alpha: 0.1),
          border: Border.all(color: MemoTheme.red.withValues(alpha: 0.5)),
          borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
        ),
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Icon(icon, size: 16, color: MemoTheme.red),
            const SizedBox(width: 8),
            Expanded(
              child: Text(
                text,
                style: TextStyle(fontSize: 12.5, color: MemoTheme.of(context).textMain),
              ),
            ),
          ],
        ),
      );

  List<Widget> _answerActions(String? lastingPolicy) => [
        TextButton(
          onPressed:
              _submitting ? null : () => setState(() => _writingReason = true),
          child: Text(L10n.t('permission_deny_reason')),
        ),
        TextButton(
          onPressed: _submitting ? null : () => _submit('deny_once'),
          child: Text(L10n.t('deny')),
        ),
        FilledButton(
          onPressed: _submitting
              ? null
              : () => _submit(
                  _always && lastingPolicy != null ? lastingPolicy : 'allow_once'),
          child: _submitting ? _spinner() : Text(L10n.t('allow_short')),
        ),
      ];

  List<Widget> _reasonActions() => [
        TextButton(
          onPressed:
              _submitting ? null : () => setState(() => _writingReason = false),
          child: Text(L10n.t('back')),
        ),
        FilledButton(
          onPressed: _submitting
              ? null
              : () => _submit('deny_once', reason: _reason.text.trim()),
          child: _submitting ? _spinner() : Text(L10n.t('permission_send_refusal')),
        ),
      ];

  Widget _spinner() => const SizedBox(
        width: 16,
        height: 16,
        child: CircularProgressIndicator(strokeWidth: 2),
      );
}
