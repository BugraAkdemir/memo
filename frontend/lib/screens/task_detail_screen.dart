import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/friendly_error.dart';
import '../core/l10n.dart';
import '../core/theme.dart';
import '../models/task_list.dart';
import '../providers/tasklist_provider.dart';
import '../providers/chat_provider.dart' show apiClientProvider;
import '../providers/auth_gate_provider.dart';
import '../providers/gate_guard.dart';
import '../widgets/error_retry.dart';
import '../widgets/task_actions.dart';
import '../widgets/task_status.dart';

/// One Self-Driving task list: what state it is in and why, what each item did,
/// and the next thing the person can do. While it runs: phase, progress, current
/// item, elapsed time, sub-agents, and a free-text instruction box that is
/// injected into the task's own chat.
class TaskDetailScreen extends ConsumerStatefulWidget {
  final String taskListId;
  final String title;
  const TaskDetailScreen({super.key, required this.taskListId, this.title = ''});

  @override
  ConsumerState<TaskDetailScreen> createState() => _TaskDetailScreenState();
}

class _TaskDetailScreenState extends ConsumerState<TaskDetailScreen> {
  final _injectCtrl = TextEditingController();
  bool _sending = false;
  bool _acting = false;
  RunningTasksNotifier? _notifier;

  /// The saved list with its items. The running info covers only a list that is
  /// being worked on right now; everything else is known from here.
  TaskList? _list;
  Object? _loadError;

  @override
  void initState() {
    super.initState();
    _notifier = ref.read(runningTasksProvider.notifier);
    WidgetsBinding.instance.addPostFrameCallback((_) => _notifier?.startPolling());
    _load();
  }

  @override
  void dispose() {
    _notifier?.stopPolling();
    _injectCtrl.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    // Reached via Navigator.push (task_activity_block.dart / tasks_screen.dart),
    // not AppShell's IndexedStack, so this only bites a narrow window: opening
    // task detail while the auth gate is still resolving/reopening. Same
    // shape as BUG-ONB11 (routines_screen.dart) — skip the fetch while
    // blocked and let build()'s gate-transition listener retry once it opens,
    // instead of a 401.
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) return;
    try {
      final list = await ref.read(apiClientProvider).getTaskList(widget.taskListId);
      if (!mounted) return;
      setState(() {
        _list = list;
        _loadError = null;
      });
    } catch (e) {
      if (mounted) setState(() => _loadError = e);
    }
  }

  RunningTaskInfo? _find(List<RunningTaskInfo> list) {
    for (final r in list) {
      if (r.id == widget.taskListId) return r;
    }
    return null;
  }

  Future<void> _send() async {
    final text = _injectCtrl.text.trim();
    if (text.isEmpty || _sending) return;
    setState(() => _sending = true);
    final reply = await ref.read(runningTasksProvider.notifier).inject(widget.taskListId, text);
    if (!mounted) return;
    setState(() => _sending = false);
    if (reply == null) return; // the text stays for another try
    // Something may have been typed after it meanwhile.
    if (_injectCtrl.text.trim() == text) _injectCtrl.clear();
    if (reply.isNotEmpty) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(reply)));
    }
  }

  /// Runs one control action; the buttons wait for it, so a double tap cannot
  /// send it twice.
  Future<void> _act(Future<void> Function(String id) action) async {
    setState(() => _acting = true);
    try {
      await action(widget.taskListId);
      await _load();
    } finally {
      if (mounted) setState(() => _acting = false);
    }
  }

  Future<void> _start() async {
    if (!await confirmTaskStart(context, ref, _list?.chatId ?? '')) return;
    if (!mounted) return;
    await _act(ref.read(runningTasksProvider.notifier).resume);
  }

  Future<void> _cancel() async {
    if (!await confirmTaskCancel(context) || !mounted) return;
    await _act(ref.read(runningTasksProvider.notifier).cancel);
  }

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final async = ref.watch(runningTasksProvider);
    final info = async.maybeWhen(data: _find, orElse: () => null);

    // Every poll of the running tasks also refreshes the saved list, so a plan
    // that gets ready, or a run that ends, shows up without leaving the screen.
    ref.listen(runningTasksProvider, (_, next) {
      if (!next.isLoading) _load();
    });
    ref.listen<AsyncValue<AuthGateInfo>>(authGateProvider, (prev, next) {
      if (authGateBlocked(prev?.valueOrNull) && !authGateBlocked(next.valueOrNull)) {
        _load();
      }
    });

    final list = _list;
    final status = info?.phase ?? list?.status;
    final title = widget.title.isNotEmpty ? widget.title : (list?.title ?? '');

    return Scaffold(
      backgroundColor: c.bgApp,
      appBar: AppBar(
        title: Text(title.isNotEmpty ? title : L10n.t('task_detail_title')),
        backgroundColor: c.bgPanel,
      ),
      body: SingleChildScrollView(
        padding: const EdgeInsets.all(16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            if (status == null) ...[
              if (_loadError != null)
                ErrorRetryLine(error: _loadError!, onRetry: _load)
              else
                const Center(child: CircularProgressIndicator()),
            ] else ...[
              _stateSection(c, status, info, list),
              if (status == 'awaiting-plan-approval')
                _PlanApprovalSection(
                  taskListId: widget.taskListId,
                  onApproved: () {
                    _notifier?.refresh();
                    _load();
                  },
                ),
              if (info != null) ..._liveSection(c, info),
              _actions(status, list),
              if (list != null && list.items.isNotEmpty) ...[
                const SizedBox(height: 20),
                Text(L10n.t('task_items_title'),
                    style: TextStyle(
                        fontSize: 15,
                        fontWeight: FontWeight.w600,
                        color: c.textMain)),
                const SizedBox(height: 8),
                for (final item in list.items)
                  _TaskItemRow(key: ValueKey(item.id), item: item),
              ],
              if (!const {'done', 'failed', 'cancelled'}.contains(status)) ...[
                const SizedBox(height: 20),
                _instructionField(),
              ],
            ],
          ],
        ),
      ),
    );
  }

  /// The state in words, what it means, and why the list stopped.
  Widget _stateSection(
      ThemeColors c, String status, RunningTaskInfo? info, TaskList? list) {
    final stuck = list?.stuckCount ?? 0;
    final done = info?.doneCount ?? list?.doneCount ?? 0;
    final total = info?.itemCount ?? list?.items.length ?? 0;
    final hint = taskStatusHint(status, stuck: stuck);
    final note = info == null ? (list?.note ?? '') : '';
    return Padding(
      padding: const EdgeInsets.only(bottom: 16),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Wrap(
            spacing: 12,
            runSpacing: 6,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              TaskStatusBadge(status, stuck: stuck),
              // BUG-PLAN11(b): the same labelled count as the chat's activity
              // block (task_activity_block.dart's _progressText).
              Text('${L10n.t('task_card_item')} $done/$total',
                  style: TextStyle(color: c.textDim, fontSize: 12)),
              if (info != null)
                Text('${L10n.t('task_elapsed')}: ${info.elapsedSec}s',
                    style: TextStyle(color: c.textDim, fontSize: 12)),
            ],
          ),
          if (total > 0) ...[
            const SizedBox(height: 12),
            LinearProgressIndicator(
              value: done / total,
              backgroundColor: c.borderSoft,
            ),
          ],
          if (hint.isNotEmpty) ...[
            const SizedBox(height: 12),
            Text(hint, style: TextStyle(color: c.textMain, fontSize: 13)),
          ],
          if (note.isNotEmpty) ...[
            const SizedBox(height: 6),
            SelectableText(
              L10n.t('task_reason', {'e': FriendlyError.describeGeneric(note)}),
              style: TextStyle(color: c.textSecondary, fontSize: 12),
            ),
          ],
        ],
      ),
    );
  }

  List<Widget> _liveSection(ThemeColors c, RunningTaskInfo info) => [
        if (info.mode == 'planlayıcı' && info.planSteps > 0) ...[
          Text('${L10n.t('taskdetail_steps')}: '
              '${info.planStepsDone}/${info.planSteps}',
              style: TextStyle(color: c.textDim, fontSize: 12)),
          const SizedBox(height: 4),
          LinearProgressIndicator(
            value: info.planStepsDone / info.planSteps,
            backgroundColor: c.borderSoft,
          ),
          if (info.stateDocBudget > 0) ...[
            const SizedBox(height: 8),
            Text(
                '${L10n.t('taskdetail_state_gauge')}: '
                '${info.stateDocTokens}/${info.stateDocBudget}',
                style: TextStyle(color: c.textDim, fontSize: 11)),
            LinearProgressIndicator(
              value: (info.stateDocTokens / info.stateDocBudget).clamp(0, 1),
              backgroundColor: c.borderSoft,
            ),
          ],
          const SizedBox(height: 16),
        ],
        if (info.currentItem.isNotEmpty) ...[
          Text(L10n.t('task_current_item'),
              style: TextStyle(color: c.textDim, fontSize: 12)),
          const SizedBox(height: 4),
          Text(info.currentItem, style: TextStyle(color: c.textMain)),
          const SizedBox(height: 16),
        ],
        if (info.subAgents.isNotEmpty) ...[
          Text(L10n.t('task_subagents'),
              style: TextStyle(color: c.textDim, fontSize: 12)),
          const SizedBox(height: 6),
          Wrap(
            spacing: 6,
            runSpacing: 6,
            children: info.subAgents
                .map((r) => Chip(
                      label: Text(r, style: const TextStyle(fontSize: 11)),
                      visualDensity: VisualDensity.compact,
                    ))
                .toList(),
          ),
          const SizedBox(height: 16),
        ],
      ];

  /// Only what works in this state; the first button is the obvious next step.
  Widget _actions(String status, TaskList? list) {
    final notifier = ref.read(runningTasksProvider.notifier);
    final stuck = list?.stuckCount ?? 0;
    final buttons = <Widget>[];
    void add(String key, IconData icon, VoidCallback onPressed,
        {bool primary = false}) {
      final press = _acting ? null : onPressed;
      final label = Text(L10n.t(key));
      buttons.add(primary
          ? FilledButton.icon(
              onPressed: press, icon: Icon(icon, size: 18), label: label)
          : OutlinedButton.icon(
              onPressed: press, icon: Icon(icon, size: 18), label: label));
    }

    final canRetry = stuck > 0 || status == 'failed';
    void addRetry({required bool primary}) => add(
        stuck > 0 ? 'task_retry_failed' : 'task_start_again',
        Icons.refresh,
        () => _act(notifier.retry),
        primary: primary);

    switch (status) {
      case 'running':
      case 'executing':
      case 'planning':
        add('task_pause', Icons.pause, () => _act(notifier.pause));
        // The steps of a planned list depend on each other and cannot be
        // skipped one by one.
        if (status != 'planning' && list != null && !list.isPlanner) {
          add('task_skip', Icons.skip_next, () => _act(notifier.skip));
        }
      case 'waiting-limit':
      case 'waiting-escalation':
        add('task_try_now', Icons.refresh, () => _act(notifier.resume),
            primary: true);
        add('task_pause', Icons.pause, () => _act(notifier.pause));
      case 'paused':
      case 'waiting-user':
        add('task_resume', Icons.play_arrow, () => _act(notifier.resume),
            primary: true);
        if (canRetry) addRetry(primary: false);
      case 'awaiting-plan-approval':
        break; // the plan above has its own button
      case 'done':
      case 'failed':
        if (canRetry) addRetry(primary: true);
      case 'cancelled':
        break;
      default:
        add('start', Icons.play_arrow, _start, primary: true);
    }
    if (!const {'done', 'failed', 'cancelled'}.contains(status)) {
      add('task_cancel', Icons.close, _cancel);
    }
    if (buttons.isEmpty) return const SizedBox.shrink();
    return Wrap(spacing: 8, runSpacing: 8, children: buttons);
  }

  Widget _instructionField() => TextField(
        controller: _injectCtrl,
        minLines: 1,
        maxLines: 4,
        decoration: InputDecoration(
          hintText: L10n.t('task_inject_hint'),
          border: const OutlineInputBorder(),
          suffixIcon: IconButton(
            icon: _sending
                ? const SizedBox(
                    width: 18, height: 18, child: CircularProgressIndicator(strokeWidth: 2))
                : const Icon(Icons.send),
            onPressed: _send,
            tooltip: L10n.t('task_inject_send'),
          ),
        ),
        onSubmitted: (_) => _send(),
      );
}

/// One item: its state, its text, and what came of it. A long account is cut to
/// three lines and opens with a tap.
class _TaskItemRow extends StatefulWidget {
  final TaskItem item;
  const _TaskItemRow({super.key, required this.item});

  @override
  State<_TaskItemRow> createState() => _TaskItemRowState();
}

class _TaskItemRowState extends State<_TaskItemRow> {
  bool _open = false;

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final item = widget.item;
    final stuck = item.status == 'stuck';
    final account = stuck && item.note.isNotEmpty
        ? L10n.t('task_reason', {'e': FriendlyError.describeGeneric(item.note)})
        : (item.status == 'done' ? item.result : '');
    return InkWell(
      onTap: account.isEmpty ? null : () => setState(() => _open = !_open),
      borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 6),
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            taskItemStatusIcon(context, item.status),
            const SizedBox(width: 10),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(item.text, style: TextStyle(color: c.textMain, fontSize: 13)),
                  if (account.isNotEmpty) ...[
                    const SizedBox(height: 2),
                    Text(
                      account,
                      maxLines: _open ? null : 3,
                      overflow: _open ? null : TextOverflow.ellipsis,
                      style: TextStyle(
                        color: stuck ? MemoTheme.red : c.textSecondary,
                        fontSize: 12,
                      ),
                    ),
                  ],
                  if (item.rounds > 0) ...[
                    const SizedBox(height: 2),
                    Text(
                      L10n.t('task_item_rounds', {'n': '${item.rounds}'}),
                      style: TextStyle(color: c.textDim, fontSize: 11),
                    ),
                  ],
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}

/// The plan of a list that waits for approval, to read, change and approve.
class _PlanApprovalSection extends ConsumerStatefulWidget {
  final String taskListId;
  final VoidCallback onApproved;
  const _PlanApprovalSection({required this.taskListId, required this.onApproved});

  @override
  ConsumerState<_PlanApprovalSection> createState() =>
      _PlanApprovalSectionState();
}

class _PlanApprovalSectionState extends ConsumerState<_PlanApprovalSection> {
  final _planCtrl = TextEditingController();
  Object? _error;
  bool _loaded = false;
  bool _busy = false;

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _planCtrl.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    try {
      final plan = await ref.read(apiClientProvider).getTaskPlanMd(widget.taskListId);
      if (!mounted) return;
      setState(() {
        _planCtrl.text = plan;
        _error = null;
        _loaded = true;
      });
    } catch (e) {
      if (mounted) setState(() => _error = e);
    }
  }

  Future<void> _approve() async {
    setState(() => _busy = true);
    try {
      final api = ref.read(apiClientProvider);
      await api.saveTaskPlanMd(widget.taskListId, _planCtrl.text);
      await api.approveTaskPlan(widget.taskListId);
      if (mounted) widget.onApproved();
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
            SnackBar(content: Text(FriendlyError.describeGeneric(e))));
      }
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    return Padding(
      padding: const EdgeInsets.only(bottom: 20),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(L10n.t('taskdetail_plan_review'),
              style: TextStyle(
                  fontSize: 15, fontWeight: FontWeight.w600, color: c.textMain)),
          const SizedBox(height: 4),
          if (_error != null)
            ErrorRetryLine(error: _error!, onRetry: _load)
          else if (!_loaded)
            const Padding(
              padding: EdgeInsets.symmetric(vertical: 12),
              child: LinearProgressIndicator(),
            )
          else ...[
            Text(L10n.t('taskdetail_plan_edit_hint'),
                style: TextStyle(fontSize: 11, color: c.textDim)),
            const SizedBox(height: 8),
            TextField(
              controller: _planCtrl,
              minLines: 8,
              maxLines: 20,
              style: const TextStyle(fontFamily: MemoTheme.monoFont, fontSize: 12),
              decoration: const InputDecoration(border: OutlineInputBorder()),
            ),
            const SizedBox(height: 8),
            FilledButton.icon(
              onPressed: _busy ? null : _approve,
              icon: _busy
                  ? const SizedBox(
                      width: 16,
                      height: 16,
                      child: CircularProgressIndicator(strokeWidth: 2))
                  : const Icon(Icons.play_arrow, size: 18),
              label: Text(L10n.t('taskdetail_plan_approve')),
            ),
          ],
        ],
      ),
    );
  }
}
