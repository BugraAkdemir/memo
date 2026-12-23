import 'package:flutter/material.dart';

import '../../core/l10n.dart';
import '../../core/theme.dart';
import 'setup_progress.dart';
import 'setup_widgets.dart';

/// The last page: every step with its state, so the user sees what is done,
/// what was skipped and what is still missing (required steps first). A row
/// takes the user back to that step.
class SetupSummaryStep extends StatelessWidget {
  final ThemeColors color;
  final List<SetupStepId> steps;
  final SetupSnapshot snapshot;

  /// Steps the user has opened at least once.
  final Set<SetupStepId> visited;
  final String Function(SetupStepId) labelOf;
  final void Function(SetupStepId) onGoTo;

  const SetupSummaryStep({
    super.key,
    required this.color,
    required this.steps,
    required this.snapshot,
    required this.visited,
    required this.labelOf,
    required this.onGoTo,
  });

  @override
  Widget build(BuildContext context) {
    return SetupCard(
      color: color,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            L10n.t('setup_summary_intro'),
            style: TextStyle(color: color.textDim, fontSize: 12, height: 1.5),
          ),
          const SizedBox(height: 12),
          for (final id in steps)
            if (id != SetupStepId.summary) _row(id),
        ],
      ),
    );
  }

  Widget _row(SetupStepId id) {
    final label = requiredSteps(snapshot).contains(id)
        ? '${labelOf(id)} *'
        : labelOf(id);
    final state = summaryStateOf(id, snapshot, visited);
    final (icon, status, tint) = switch (state) {
      SetupSummaryState.missing => (
        Icons.error_outline,
        'setup_summary_missing',
        MemoTheme.warningOrange,
      ),
      SetupSummaryState.downloading => (
        Icons.downloading_rounded,
        'setup_summary_downloading',
        MemoTheme.warningOrange,
      ),
      SetupSummaryState.done => (
        Icons.check_circle_outline,
        'setup_summary_done',
        MemoTheme.green,
      ),
      SetupSummaryState.reviewed => (
        Icons.check_circle_outline,
        'setup_summary_reviewed',
        color.textDim,
      ),
      SetupSummaryState.skipped => (
        Icons.remove_circle_outline,
        'setup_summary_skipped',
        color.textDim,
      ),
    };
    // What it costs, where skipping costs something.
    final cost = state != SetupSummaryState.skipped
        ? null
        : switch (id) {
            SetupStepId.embedding => 'setup_summary_no_memory',
            SetupStepId.model => 'setup_summary_no_model',
            _ => null,
          };
    return InkWell(
      key: Key('setup_summary_${id.name}'),
      onTap: () => onGoTo(id),
      borderRadius: BorderRadius.circular(8),
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 8, horizontal: 4),
        child: Row(
          children: [
            Icon(icon, size: 18, color: tint),
            const SizedBox(width: 10),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(label, style: TextStyle(color: color.textMain)),
                  if (cost != null)
                    Text(
                      L10n.t(cost),
                      style: TextStyle(
                        color: MemoTheme.warningOrange,
                        fontSize: 12,
                        height: 1.4,
                      ),
                    ),
                ],
              ),
            ),
            const SizedBox(width: 8),
            Text(L10n.t(status), style: TextStyle(color: tint, fontSize: 12)),
          ],
        ),
      ),
    );
  }
}
