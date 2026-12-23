import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import '../../../core/theme.dart';
import '../../../core/l10n.dart';
import '../../../core/friendly_error.dart';
import '../../error_retry.dart';
import '../../../providers/chat_provider.dart';
import '../../../providers/settings_provider.dart';
import '../../../models/dream.dart';
import '../../../models/memory_lifecycle.dart';

class DreamTab extends ConsumerStatefulWidget {
  const DreamTab({super.key});

  @override
  ConsumerState<DreamTab> createState() => _DreamTabState();
}

class _DreamTabState extends ConsumerState<DreamTab> {
  final _delayController = TextEditingController();
  final _intervalController = TextEditingController();
  bool _settingsInitialized = false;
  bool? _enabled;
  bool _saving = false;
  String? _saveError;

  bool _running = false;
  DreamRunResult? _runResult;
  String? _runError;

  List<TidyRun> _runs = const [];
  bool _undoing = false;

  @override
  void initState() {
    super.initState();
    _loadRuns();
  }

  Future<void> _loadRuns() async {
    try {
      final runs = await ref.read(apiClientProvider).listDreamRuns();
      if (mounted) setState(() => _runs = runs);
    } catch (_) {
      // Older backend, or not signed in yet: the list just stays empty.
    }
  }

  Future<void> _undo(TidyRun run) async {
    final messenger = ScaffoldMessenger.of(context);
    setState(() => _undoing = true);
    try {
      final n = await ref.read(apiClientProvider).undoDreamRun(run.id);
      messenger.showSnackBar(
        SnackBar(content: Text(L10n.t('memory_restored_success', {'n': '$n'}))),
      );
      if (mounted) await _loadRuns();
    } catch (e) {
      messenger.showSnackBar(
        SnackBar(
          content: Text(
            '${L10n.t('error')}: ${FriendlyError.describeGeneric(e)}',
          ),
        ),
      );
    } finally {
      if (mounted) setState(() => _undoing = false);
    }
  }

  @override
  void dispose() {
    _delayController.dispose();
    _intervalController.dispose();
    super.dispose();
  }

  Future<void> _save(DreamSettings current) async {
    final enabled = _enabled ?? current.enabled;
    final delay =
        int.tryParse(_delayController.text) ?? current.initialDelayMinutes;
    final interval =
        int.tryParse(_intervalController.text) ?? current.intervalHours;

    setState(() {
      _saving = true;
      _saveError = null;
    });
    try {
      await ref
          .read(dreamSettingsProvider.notifier)
          .save(
            enabled: enabled,
            initialDelayMinutes: delay,
            intervalHours: interval,
          );
      if (mounted) {
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text(L10n.t('saved'))));
      }
    } catch (e) {
      if (mounted) {
        setState(
          () => _saveError = FriendlyError.describeGeneric(e),
        );
      }
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  Future<void> _runNow() async {
    setState(() {
      _running = true;
      _runError = null;
      _runResult = null;
    });
    try {
      final result = await ref.read(apiClientProvider).runDreamNow();
      if (mounted) setState(() => _runResult = result);
      if (mounted) await _loadRuns();
    } catch (e) {
      if (mounted) setState(() => _runError = FriendlyError.describeGeneric(e));
    } finally {
      if (mounted) setState(() => _running = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    final settingsAsync = ref.watch(dreamSettingsProvider);

    return ListView(
      padding: const EdgeInsets.all(32),
      children: [
        Text(
          L10n.t('tab_dream'),
          style: Theme.of(context).textTheme.titleLarge?.copyWith(
            fontWeight: FontWeight.bold,
            color: theme.textMain,
          ),
        ),
        const SizedBox(height: 8),
        Text(
          L10n.t('dream_subtitle'),
          style: TextStyle(color: theme.textDim, fontSize: 13),
        ),
        const SizedBox(height: 20),
        settingsAsync.when(
          loading: () => const Center(child: CircularProgressIndicator()),
          error: (e, _) => ErrorRetryLine(
            error: e,
            onRetry: () => ref.invalidate(dreamSettingsProvider),
          ),
          data: (settings) {
            if (!_settingsInitialized) {
              _enabled = settings.enabled;
              _delayController.text = settings.initialDelayMinutes.toString();
              _intervalController.text = settings.intervalHours.toString();
              _settingsInitialized = true;
            }

            return Container(
              padding: const EdgeInsets.all(16),
              decoration: BoxDecoration(
                color: theme.bgPanel,
                borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
                border: Border.all(color: theme.borderSoft),
              ),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  Row(
                    children: [
                      Expanded(
                        child: Text(
                          L10n.t('dream_enabled_label'),
                          style: TextStyle(
                            fontSize: 14,
                            fontWeight: FontWeight.w500,
                            color: theme.textMain,
                          ),
                        ),
                      ),
                      Switch(
                        value: _enabled ?? settings.enabled,
                        onChanged: (v) => setState(() => _enabled = v),
                        activeThumbColor: MemoTheme.accent,
                      ),
                    ],
                  ),
                  const SizedBox(height: 14),
                  _DreamNumberField(
                    label: L10n.t('dream_initial_delay_label'),
                    controller: _delayController,
                    hint: '5',
                  ),
                  const SizedBox(height: 12),
                  _DreamNumberField(
                    label: L10n.t('dream_interval_label'),
                    controller: _intervalController,
                    hint: '24',
                  ),
                  if (_saveError != null) ...[
                    const SizedBox(height: 10),
                    Text(
                      _saveError!,
                      style: TextStyle(color: MemoTheme.red, fontSize: 12),
                    ),
                  ],
                  const SizedBox(height: 14),
                  Row(
                    mainAxisAlignment: MainAxisAlignment.end,
                    children: [
                      ElevatedButton(
                        onPressed: _saving ? null : () => _save(settings),
                        child: _saving
                            ? const SizedBox(
                                width: 14,
                                height: 14,
                                child: CircularProgressIndicator(
                                  strokeWidth: 2,
                                ),
                              )
                            : Text(L10n.t('save')),
                      ),
                    ],
                  ),
                ],
              ),
            );
          },
        ),
        const SizedBox(height: 28),
        Text(
          L10n.t('dream_run_now_title'),
          style: Theme.of(context).textTheme.titleMedium?.copyWith(
            fontWeight: FontWeight.bold,
            color: theme.textMain,
          ),
        ),
        const SizedBox(height: 8),
        Text(
          L10n.t('dream_run_now_hint'),
          style: TextStyle(color: theme.textDim, fontSize: 13),
        ),
        const SizedBox(height: 12),
        Row(
          children: [
            ElevatedButton(
              onPressed: _running ? null : _runNow,
              child: _running
                  ? const SizedBox(
                      width: 14,
                      height: 14,
                      child: CircularProgressIndicator(strokeWidth: 2),
                    )
                  : Text(L10n.t('dream_run_now_btn')),
            ),
          ],
        ),
        if (_runError != null)
          Padding(
            padding: const EdgeInsets.only(top: 12),
            child: Text(
              _runError!,
              style: TextStyle(color: MemoTheme.red, fontSize: 12),
            ),
          ),
        if (_runResult != null)
          Padding(
            padding: const EdgeInsets.only(top: 12),
            child: Text(
              _runResult!.ran
                  ? L10n.t('dream_run_result_compressed', {
                      'before': '${_runResult!.before}',
                      'after': '${_runResult!.after}',
                    })
                  : _runResult!.unusable
                  ? L10n.t('dream_run_result_unusable')
                  : _runResult!.before < 2
                  ? L10n.t('dream_run_result_not_enough')
                  : L10n.t('dream_run_result_nothing'),
              style: TextStyle(
                fontSize: 13,
                color: _runResult!.ran ? MemoTheme.accent : theme.textDim,
              ),
            ),
          ),
        if (_runs.isNotEmpty) ...[
          const SizedBox(height: 28),
          Text(
            L10n.t('dream_runs_title'),
            style: Theme.of(context).textTheme.titleMedium?.copyWith(
              fontWeight: FontWeight.bold,
              color: theme.textMain,
            ),
          ),
          const SizedBox(height: 8),
          Text(
            L10n.t('dream_runs_hint'),
            style: TextStyle(color: theme.textDim, fontSize: 13),
          ),
          const SizedBox(height: 12),
          for (final run in _runs) _runTile(context, run),
        ],
      ],
    );
  }

  Widget _runTile(BuildContext context, TidyRun run) {
    final theme = MemoTheme.of(context);
    return Container(
      margin: const EdgeInsets.only(bottom: 8),
      padding: const EdgeInsets.fromLTRB(12, 10, 12, 4),
      decoration: BoxDecoration(
        color: theme.bgPanel,
        borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
        border: Border.all(color: theme.borderSoft),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            memoryDate(run.at),
            style: TextStyle(fontSize: 11, color: theme.textDim),
          ),
          for (final change in run.changes) ...[
            const SizedBox(height: 8),
            for (final line in change.from)
              Text(
                '− $line',
                maxLines: 4,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 12, color: theme.textDim),
              ),
            Text(
              '+ ${change.into}',
              maxLines: 6,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 13, color: theme.textMain),
            ),
          ],
          TextButton(
            onPressed: _undoing ? null : () => _undo(run),
            child: Text(L10n.t('dream_undo_btn')),
          ),
        ],
      ),
    );
  }
}

class _DreamNumberField extends StatelessWidget {
  final String label;
  final TextEditingController controller;
  final String hint;

  const _DreamNumberField({
    required this.label,
    required this.controller,
    required this.hint,
  });

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    return Row(
      children: [
        Expanded(
          child: Text(
            label,
            style: const TextStyle(fontWeight: FontWeight.w500, fontSize: 13),
          ),
        ),
        SizedBox(
          width: 100,
          height: 36,
          child: TextField(
            controller: controller,
            keyboardType: TextInputType.number,
            inputFormatters: [FilteringTextInputFormatter.digitsOnly],
            style: const TextStyle(fontSize: 13),
            textAlign: TextAlign.center,
            decoration: InputDecoration(
              hintText: hint,
              contentPadding: const EdgeInsets.symmetric(horizontal: 8),
              filled: true,
              fillColor: theme.bgApp,
              border: OutlineInputBorder(
                borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
                borderSide: BorderSide(color: theme.borderSoft),
              ),
              enabledBorder: OutlineInputBorder(
                borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
                borderSide: BorderSide(color: theme.borderSoft),
              ),
              focusedBorder: OutlineInputBorder(
                borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
                borderSide: BorderSide(color: MemoTheme.accent),
              ),
            ),
          ),
        ),
      ],
    );
  }
}
