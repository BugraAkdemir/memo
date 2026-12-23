import 'package:flutter/material.dart';

import '../core/l10n.dart';
import '../core/theme.dart';

/// Whether a list with this status is being worked on right now.
bool isTaskWorking(String status) =>
    status == 'running' || status == 'planning' || status == 'executing';

/// Whether a list waits for something and goes on by itself.
bool isTaskWaiting(String status) =>
    status == 'waiting-limit' || status == 'waiting-escalation';

/// Whether a list occupies its chat: it works, or will go on by itself.
bool isTaskActive(String status) =>
    isTaskWorking(status) || isTaskWaiting(status);

/// A list's state in two or three words. [stuck] is how many of its items did
/// not finish: the backend calls a list "done" as soon as one item worked out.
String taskStatusLabel(String status, {int stuck = 0}) {
  return L10n.t(switch (status) {
    'running' || 'executing' => 'task_phase_executing',
    'planning' => 'task_phase_planning',
    'awaiting-plan-approval' => 'task_phase_awaiting_plan',
    'waiting-limit' => 'task_phase_waiting_limit',
    'waiting-user' => 'task_phase_waiting_user',
    'waiting-escalation' => 'task_phase_waiting_connection',
    'paused' => 'taskloop_paused',
    'done' => stuck > 0 ? 'task_status_partly' : 'taskloop_done',
    'failed' => 'task_status_failed',
    'cancelled' => 'task_status_cancelled',
    _ => 'taskloop_idle',
  });
}

/// One sentence on what the state means for the person, or '' while the list is
/// simply being worked on.
String taskStatusHint(String status, {int stuck = 0}) {
  final key = switch (status) {
    'running' || 'executing' => '',
    'planning' => 'task_hint_planning',
    'awaiting-plan-approval' => 'task_hint_awaiting_plan',
    'waiting-limit' => 'task_hint_waiting_limit',
    'waiting-user' => 'task_hint_waiting_user',
    'waiting-escalation' => 'taskdetail_waiting_escalation',
    'paused' => 'task_hint_paused',
    'done' => stuck > 0 ? 'task_hint_partly' : 'task_hint_done',
    'failed' => stuck > 0 ? 'task_hint_partly' : 'task_hint_failed',
    'cancelled' => 'task_hint_cancelled',
    _ => 'task_hint_idle',
  };
  return key.isEmpty ? '' : L10n.t(key, {'n': '$stuck'});
}

/// A small rounded pill showing a task list's status / phase. Shared by the
/// task list screen and the task detail screen so the visual language stays
/// consistent as v4.4.0 adds planning/executing/waiting-limit/… phases.
class TaskStatusBadge extends StatelessWidget {
  final String status;
  final int stuck;
  const TaskStatusBadge(this.status, {super.key, this.stuck = 0});

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final (color, sign) = _style(c);
    final label = taskStatusLabel(status, stuck: stuck);
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 2),
      decoration: BoxDecoration(
        color: color.withValues(alpha: 0.15),
        borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
        border: Border.all(color: color.withValues(alpha: 0.3)),
      ),
      child: Text(
        sign.isEmpty ? label : '$sign $label',
        style: TextStyle(fontSize: 12, color: color),
      ),
    );
  }

  (Color, String) _style(ThemeColors c) {
    switch (status) {
      case 'running':
      case 'executing':
        return (MemoTheme.accent, '●');
      case 'planning':
        return (MemoTheme.accent, '◔');
      case 'awaiting-plan-approval':
        return (MemoTheme.warningOrange, '?');
      case 'done':
        return stuck > 0
            ? (MemoTheme.warningOrange, '!')
            : (MemoTheme.green, '✓');
      case 'paused':
        return (MemoTheme.warningOrange, '⏸');
      case 'waiting-limit':
      case 'waiting-escalation':
        return (MemoTheme.warningOrange, '⏳');
      case 'waiting-user':
        return (MemoTheme.warningOrange, '⚠');
      case 'failed':
        return (MemoTheme.red, '✕');
      case 'cancelled':
        return (c.textDim, '⊘');
      default:
        return (c.textDim, '');
    }
  }
}

/// Leading icon for a single task item row.
Widget taskItemStatusIcon(BuildContext context, String status) {
  switch (status) {
    case 'done':
      return Icon(Icons.check_circle, size: 18, color: MemoTheme.green);
    case 'stuck':
      return Icon(Icons.error, size: 18, color: MemoTheme.red);
    case 'running':
      return const SizedBox(
        width: 18,
        height: 18,
        child: CircularProgressIndicator(strokeWidth: 2),
      );
    default:
      return Icon(Icons.circle_outlined, size: 18, color: MemoTheme.of(context).textDim);
  }
}
