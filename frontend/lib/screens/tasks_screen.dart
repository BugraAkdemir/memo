import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/l10n.dart';
import '../core/theme.dart';
import '../models/chat.dart';
import '../models/task_list.dart';
import '../providers/tasklist_provider.dart';
import '../providers/chat_provider.dart';
import '../core/friendly_error.dart';
import '../widgets/new_task_list_dialog.dart';
import '../widgets/task_actions.dart';
import '../widgets/task_status.dart';
import 'task_detail_screen.dart';

class TasksScreen extends ConsumerStatefulWidget {
  /// The agent chat this screen was opened from. Pre-selects that chat as
  /// the target for newly created lists (a task list can only be bound to
  /// an agent chat; this screen is opened from a project chat's top bar).
  final String? initialChatId;

  const TasksScreen({super.key, this.initialChatId});

  @override
  ConsumerState<TasksScreen> createState() => _TasksScreenState();
}

class _TasksScreenState extends ConsumerState<TasksScreen> {
  /// Captured while the widget is alive so dispose() can stop the poll
  /// without touching `ref` — Riverpod throws "Cannot use ref after the
  /// widget was disposed" from ConsumerState.ref during unmount, which is
  /// what this screen used to do on every close.
  TaskListsNotifier? _lists;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted) return;
      _lists = ref.read(taskListsProvider.notifier);
      _lists!.startPolling();
    });
  }

  @override
  void dispose() {
    _lists?.stopPolling();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final listsAsync = ref.watch(taskListsProvider);
    final agentChats = (ref.watch(chatListProvider).valueOrNull ?? [])
        .where((chat) => chat.isAgentChat)
        .toList();

    return Scaffold(
      backgroundColor: c.bgApp,
      body: Column(
        children: [
          Container(
            padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 12),
            decoration: BoxDecoration(
              color: c.bgPanel,
              border: Border(bottom: BorderSide(color: c.borderSoft)),
            ),
            child: Row(
              children: [
                if (Navigator.of(context).canPop())
                  IconButton(
                    icon: const Icon(Icons.arrow_back),
                    color: c.textSecondary,
                    onPressed: () => Navigator.of(context).pop(),
                  ),
                Icon(Icons.checklist, size: 20, color: c.textSecondary),
                const SizedBox(width: 8),
                Expanded(
                  child: Text(
                    L10n.t('taskloop_title'),
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontSize: 16,
                      fontWeight: FontWeight.w600,
                      color: c.textMain,
                    ),
                  ),
                ),
                const SizedBox(width: 8),
                ElevatedButton.icon(
                  onPressed:
                      agentChats.isEmpty ? null : () => _showCreateDialog(agentChats),
                  icon: const Icon(Icons.add, size: 16),
                  label: Text(L10n.t('taskloop_new_list')),
                  style: ElevatedButton.styleFrom(
                    backgroundColor: MemoTheme.accent,
                    foregroundColor: MemoTheme.of(context).textInverse,
                    textStyle: const TextStyle(fontSize: 12),
                    padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
                  ),
                ),
              ],
            ),
          ),
          if (agentChats.isEmpty)
            Container(
              width: double.infinity,
              padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 10),
              color: Colors.orange.withValues(alpha: 0.12),
              child: Text(
                L10n.t('tasklist_no_agent_chats'),
                style: TextStyle(fontSize: 12, color: c.textSecondary),
              ),
            ),
          Expanded(
            child: listsAsync.when(
              data: (lists) {
                if (lists.isEmpty) {
                  return Center(
                    child: Column(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        Icon(Icons.inbox_outlined, size: 48, color: c.textDim),
                        const SizedBox(height: 12),
                        Text(
                          L10n.t('taskloop_empty'),
                          style: TextStyle(fontSize: 15, color: c.textSecondary),
                        ),
                        const SizedBox(height: 4),
                        Text(
                          L10n.t('taskloop_empty_desc'),
                          style: TextStyle(fontSize: 12, color: c.textDim),
                        ),
                      ],
                    ),
                  );
                }
                return ListView.builder(
                  padding: const EdgeInsets.all(16),
                  itemCount: lists.length,
                  itemBuilder: (context, index) {
                    final info = lists[index];
                    return _TaskListCard(
                      info: info,
                      // Lists of different chats run side by side; within one
                      // chat the backend refuses a second one.
                      startBlocked: lists.any((other) =>
                          other.id != info.id &&
                          other.chatId.isNotEmpty &&
                          other.chatId == info.chatId &&
                          isTaskActive(other.status)),
                      // The detail screen carries the live view, the plan to
                      // approve, and what became of each item.
                      onOpen: () => _open(info.id, info.title),
                      onStart: () => _startList(info.id, info.chatId),
                      onResume: () => ref
                          .read(taskListsProvider.notifier)
                          .startTaskList(info.id),
                      onRetry: () => ref
                          .read(taskListsProvider.notifier)
                          .retryTaskList(info.id),
                      onPause: () => ref
                          .read(taskListsProvider.notifier)
                          .stopTaskList(info.id),
                      onDelete: () => _deleteList(info.id),
                    );
                  },
                );
              },
              loading: () => const Center(child: CircularProgressIndicator()),
              error: (e, _) => Center(
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Icon(Icons.cloud_off, size: 48, color: c.textDim),
                    const SizedBox(height: 12),
                    Text(
                      '${L10n.t('error')}: ${FriendlyError.describeGeneric(e)}',
                      style: TextStyle(fontSize: 13, color: c.textSecondary),
                      textAlign: TextAlign.center,
                    ),
                    const SizedBox(height: 12),
                    TextButton.icon(
                      onPressed: () => ref.invalidate(taskListsProvider),
                      icon: const Icon(Icons.refresh, size: 16),
                      label: Text(L10n.t('retry')),
                    ),
                  ],
                ),
              ),
            ),
          ),
        ],
      ),
    );
  }

  void _open(String id, String title) {
    Navigator.of(context).push(MaterialPageRoute(
      builder: (_) => TaskDetailScreen(taskListId: id, title: title),
    ));
  }

  Future<void> _showCreateDialog(List<ChatSession> agentChats) async {
    final created = await showNewTaskListDialog(
      context,
      chats: agentChats,
      initialChatId: widget.initialChatId,
    );
    if (created == null || !mounted) return;
    final (list, start) = created;
    if (start) await _startList(list.id, list.chatId);
  }

  Future<void> _startList(String listId, String chatId) async {
    if (!await confirmTaskStart(context, ref, chatId) || !mounted) return;
    await ref.read(taskListsProvider.notifier).startTaskList(listId);
  }

  void _deleteList(String listId) {
    showDialog(
      context: context,
      builder: (ctx) {
        final c = MemoTheme.of(ctx);
        return AlertDialog(
          backgroundColor: c.bgPanel,
          title: Text(L10n.t('delete')),
          content: Text(L10n.t('taskloop_delete_confirm')),
          actions: [
            TextButton(
              onPressed: () => Navigator.of(ctx).pop(),
              child: Text(L10n.t('cancel')),
            ),
            ElevatedButton(
              onPressed: () {
                ref.read(taskListsProvider.notifier).deleteTaskList(listId);
                Navigator.of(ctx).pop();
              },
              style: ElevatedButton.styleFrom(
                backgroundColor: MemoTheme.red,
                foregroundColor: MemoTheme.of(context).textInverse,
              ),
              child: Text(L10n.t('delete')),
            ),
          ],
        );
      },
    );
  }

}

class _TaskListCard extends StatelessWidget {
  final TaskListInfo info;
  final bool startBlocked;
  final VoidCallback onOpen;
  final VoidCallback onStart;
  final VoidCallback onResume;
  final VoidCallback onRetry;
  final VoidCallback onPause;
  final VoidCallback onDelete;

  const _TaskListCard({
    required this.info,
    this.startBlocked = false,
    required this.onOpen,
    required this.onStart,
    required this.onResume,
    required this.onRetry,
    required this.onPause,
    required this.onDelete,
  });

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    // Why it stopped; the item count alone does not say it.
    final reason = isTaskWorking(info.status) || info.note.isEmpty
        ? ''
        : L10n.t('task_reason', {'e': FriendlyError.describeGeneric(info.note)});

    return Card(
      color: c.bgPanel,
      margin: const EdgeInsets.only(bottom: 8),
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
        side: BorderSide(color: c.borderSoft),
      ),
      child: InkWell(
        onTap: onOpen,
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
        child: Padding(
          padding: const EdgeInsets.all(12),
          child: Row(
            children: [
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      info.title,
                      style: TextStyle(
                        fontSize: 14,
                        fontWeight: FontWeight.w600,
                        color: c.textMain,
                      ),
                      overflow: TextOverflow.ellipsis,
                    ),
                    const SizedBox(height: 6),
                    TaskStatusBadge(info.status, stuck: info.stuckCount),
                    const SizedBox(height: 6),
                    Text(
                      // BUG-PLAN11(b): this card used to show only the item
                      // count ("N/M tamamlandı") — the detail screen and the
                      // chat activity block both already show a step count
                      // too for planner-mode lists. Same task_card_step/
                      // task_card_item labels as those two, so all three
                      // surfaces finally read the same way.
                      [
                        if (info.isPlanner && info.planSteps > 0)
                          '${L10n.t('task_card_step')} ${info.planStepsDone}/${info.planSteps}',
                        '${L10n.t('task_card_item')} ${info.doneCount}/${info.itemCount}',
                        '${L10n.t('taskloop_updated')}: ${info.updatedAt}',
                      ].join('  ·  '),
                      style: TextStyle(fontSize: 12, color: c.textDim),
                    ),
                    if (reason.isNotEmpty) ...[
                      const SizedBox(height: 4),
                      Text(
                        reason,
                        maxLines: 2,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(fontSize: 12, color: c.textSecondary),
                      ),
                    ],
                  ],
                ),
              ),
              ?_nextAction(c),
              IconButton(
                icon: const Icon(Icons.delete_outline, size: 18),
                onPressed: onDelete,
                color: c.textDim,
                tooltip: L10n.t('delete'),
              ),
            ],
          ),
        ),
      ),
    );
  }

  /// The one obvious next step for a list in this state, or null when nothing is
  /// left to do.
  Widget? _nextAction(ThemeColors c) {
    Widget button(IconData icon, Color color, String key, VoidCallback onPressed,
            {bool starts = false}) =>
        IconButton(
          icon: Icon(icon, size: 20, color: starts && startBlocked ? c.textDim : color),
          onPressed: starts && startBlocked ? null : onPressed,
          tooltip:
              L10n.t(starts && startBlocked ? 'taskloop_another_running' : key),
        );

    if (isTaskActive(info.status)) {
      return button(Icons.pause, MemoTheme.warningOrange, 'task_pause', onPause);
    }
    switch (info.status) {
      case 'awaiting-plan-approval':
        return button(Icons.fact_check_outlined, MemoTheme.accent,
            'task_card_view_approve_plan', onOpen);
      case 'paused':
      case 'waiting-user':
        return button(
            Icons.play_arrow, MemoTheme.green, 'task_resume', onResume,
            starts: true);
      case 'failed':
      case 'done':
        if (info.stuckCount == 0 && info.status == 'done') return null;
        return button(
            Icons.refresh,
            MemoTheme.accent,
            info.stuckCount > 0 ? 'task_retry_failed' : 'task_start_again',
            onRetry,
            starts: true);
      case 'cancelled':
        return null;
      default:
        return button(Icons.play_arrow, MemoTheme.green, 'start', onStart,
            starts: true);
    }
  }
}
