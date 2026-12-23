import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/l10n.dart';
import '../../../core/theme.dart';
import '../../../providers/provider_provider.dart';
import '../../../providers/taskloop_settings_provider.dart';
import '../../agent/subagent_settings.dart';
import '../../../providers/chat_provider.dart'
    show apiClientProvider, errorMessageProvider;
import '../../../core/friendly_error.dart';
import '../../error_retry.dart';

class TaskLoopTab extends ConsumerStatefulWidget {
  const TaskLoopTab({super.key});

  @override
  ConsumerState<TaskLoopTab> createState() => _TaskLoopTabState();
}

class _TaskLoopTabState extends ConsumerState<TaskLoopTab> {
  /// What the page shows: the saved settings plus the changes on their way.
  Map<String, dynamic> _s = {};
  Map<String, dynamic> _saved = {};
  final List<Map<String, dynamic>> _pending = [];
  Future<void> _queue = Future.value();

  static const _unset = '__unset__';
  static const _local = 'local';

  /// Shows the change at once and saves it. Changes are sent one after another,
  /// because each request carries every setting; one that cannot be saved goes
  /// back to its saved value.
  void _save(Map<String, dynamic> patch) {
    final api = ref.read(apiClientProvider);
    _pending.add(patch);
    setState(() => _s = {..._s, ...patch});
    _queue = _queue.then((_) async {
      Object? error;
      try {
        _saved = await api.updateTaskLoopSettings({..._saved, ...patch});
      } catch (e) {
        error = e;
      }
      _pending.remove(patch);
      if (!mounted) return;
      if (error != null) {
        ref.read(errorMessageProvider.notifier).state =
            '${L10n.t('error')}: ${FriendlyError.describeGeneric(error)}';
      }
      setState(() {
        _s = {..._saved};
        for (final waiting in _pending) {
          _s.addAll(waiting);
        }
      });
    });
  }

  List<String> _modelOptions(List<dynamic> providers) {
    final out = <String>[_unset, _local];
    for (final p in providers) {
      if (p.enabled != true) continue;
      final model = (p.model as String?)?.trim() ?? '';
      if (model.isNotEmpty && !out.contains(model)) out.add(model);
    }
    return out;
  }

  String _modelLabel(String v) {
    if (v == _unset) return L10n.t('taskloop_model_unset');
    if (v == _local) return L10n.t('taskloop_local_model');
    return v;
  }

  Widget _modelDropdown(
      ThemeColors c, String labelKey, String key, List<dynamic> providers) {
    final opts = _modelOptions(providers);
    final current = (_s[key] as String?)?.trim() ?? '';
    final value = current.isEmpty ? _unset : current;
    return Padding(
      padding: const EdgeInsets.only(bottom: 12),
      child: DropdownButtonFormField<String>(
        // The field keeps its own choice; a refused change has to undo it.
        key: ValueKey('$key=$value'),
        initialValue: value,
        isExpanded: true,
        decoration: InputDecoration(
          labelText: L10n.t(labelKey),
          border: const OutlineInputBorder(),
          isDense: true,
        ),
        items: [
          for (final o in opts)
            DropdownMenuItem(
              value: o,
              child: Text(_modelLabel(o), overflow: TextOverflow.ellipsis),
            ),
          // A saved model that no enabled provider offers is still what a task
          // would use; showing "same as the chat" instead would be wrong.
          if (!opts.contains(value))
            DropdownMenuItem(
              value: value,
              child: Text(
                L10n.t('taskloop_model_unavailable', {'model': value}),
                overflow: TextOverflow.ellipsis,
              ),
            ),
        ],
        onChanged: (v) => _save({key: v == _unset ? '' : v}),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final settingsAsync = ref.watch(taskLoopSettingsProvider);
    final providersAsync = ref.watch(providerListProvider);

    // An empty answer means "not loaded yet" (the sign-in is still open): saving
    // on top of it would overwrite every other setting with nothing.
    final loaded = settingsAsync.valueOrNull;
    if (_saved.isEmpty && loaded != null && loaded.isNotEmpty) {
      _saved = Map<String, dynamic>.from(loaded);
      _s = {..._saved};
    }

    return SingleChildScrollView(
      padding: const EdgeInsets.all(24),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          const SubagentSettings(),
          const SizedBox(height: 24),
          Text(
            L10n.t('taskloop_settings'),
            style: TextStyle(
                fontSize: 18, fontWeight: FontWeight.w600, color: c.textMain),
          ),
          const SizedBox(height: 8),
          Text(L10n.t('taskloop_description'),
              style: TextStyle(fontSize: 13, color: c.textSecondary)),
          const SizedBox(height: 24),
          if (_saved.isEmpty)
            settingsAsync.hasError
                ? ErrorRetryLine(
                    error: settingsAsync.error!,
                    onRetry: () => ref.invalidate(taskLoopSettingsProvider),
                  )
                : const Center(child: CircularProgressIndicator())
          else
            _panel(
              c,
              icon: Icons.alt_route,
              title: L10n.t('taskloop_planned_title'),
              children: [
                providersAsync.when(
                  data: (providers) => Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      _modelDropdown(
                          c, 'taskloop_planner_model', 'planner_model', providers),
                      _modelDropdown(
                          c, 'taskloop_coder_model', 'coder_model', providers),
                      _modelDropdown(c, 'taskloop_verifier_model',
                          'verifier_model', providers),
                    ],
                  ),
                  loading: () => const LinearProgressIndicator(),
                  error: (e, _) => ErrorRetryLine(
                    error: e,
                    onRetry: () => ref.invalidate(providerListProvider),
                  ),
                ),
                const SizedBox(height: 8),
                _granularity(c),
                const SizedBox(height: 4),
                SwitchListTile(
                  contentPadding: EdgeInsets.zero,
                  title: Text(L10n.t('taskloop_auto_approve')),
                  subtitle: Text(L10n.t('taskloop_auto_approve_desc'),
                      style: TextStyle(fontSize: 11, color: c.textDim)),
                  value: _s['auto_approve_plan'] == true,
                  onChanged: (v) => _save({'auto_approve_plan': v}),
                ),
                SwitchListTile(
                  contentPadding: EdgeInsets.zero,
                  title: Text(L10n.t('taskloop_task_memory')),
                  subtitle: Text(L10n.t('taskloop_task_memory_desc'),
                      style: TextStyle(fontSize: 11, color: c.textDim)),
                  value: _s['task_memory'] == true,
                  onChanged: (v) => _save({'task_memory': v}),
                ),
                const SizedBox(height: 8),
                _intField('taskloop_max_parallel', 'max_parallel_steps', 1, 16),
                _intField(
                    'taskloop_max_attempts', 'max_executor_attempts', 1, 10),
                _intField('taskloop_state_budget', 'handoff_state_max_tokens',
                    500, 100000),
              ],
            ),
        ],
      ),
    );
  }

  Widget _granularity(ThemeColors c) {
    final v = (_s['step_granularity'] as String?) ?? 'hybrid';
    return TaskLoopGranularityRow(
      color: c,
      value: v,
      enabled: true,
      onSelect: (key) => _save({'step_granularity': key}),
    );
  }

  Widget _intField(String labelKey, String key, int min, int max) {
    final value = _s[key];
    return TaskLoopNumberField(
      label: L10n.t(labelKey),
      value: value is num ? value.toInt() : null,
      min: min,
      max: max,
      onSave: (n) => _save({key: n}),
    );
  }

  Widget _panel(ThemeColors c,
      {required IconData icon,
      required String title,
      required List<Widget> children}) {
    return Container(
      padding: const EdgeInsets.all(16),
      decoration: BoxDecoration(
        color: c.bgPanel,
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
        border: Border.all(color: c.borderSoft),
      ),
      // Switches paint their ink on the nearest Material; without one of its own
      // the panel's background would cover it.
      child: Material(
        type: MaterialType.transparency,
        child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(children: [
            Icon(icon, size: 20, color: c.textSecondary),
            const SizedBox(width: 8),
            Expanded(
              child: Text(title,
                  style: TextStyle(
                      fontSize: 14,
                      fontWeight: FontWeight.w600,
                      color: c.textMain)),
            ),
          ]),
          const SizedBox(height: 12),
          ...children,
        ],
        ),
      ),
    );
  }
}

/// A whole number that is saved when the person leaves the field or presses
/// Enter. A number out of range is marked and not saved; the field goes back to
/// the saved one when a save is refused.
class TaskLoopNumberField extends StatefulWidget {
  final String label;
  final int? value;
  final int min;
  final int max;
  final ValueChanged<int> onSave;

  const TaskLoopNumberField({
    super.key,
    required this.label,
    required this.value,
    required this.min,
    required this.max,
    required this.onSave,
  });

  @override
  State<TaskLoopNumberField> createState() => _TaskLoopNumberFieldState();
}

class _TaskLoopNumberFieldState extends State<TaskLoopNumberField> {
  late final _ctrl = TextEditingController(text: _saved);
  final _focus = FocusNode();
  bool _wrong = false;

  String get _saved => widget.value?.toString() ?? '';

  @override
  void initState() {
    super.initState();
    _focus.addListener(() {
      if (!_focus.hasFocus) _commit();
    });
  }

  @override
  void didUpdateWidget(TaskLoopNumberField old) {
    super.didUpdateWidget(old);
    if (widget.value != old.value && !_focus.hasFocus) {
      _ctrl.text = _saved;
      _wrong = false;
    }
  }

  @override
  void dispose() {
    _focus.dispose();
    _ctrl.dispose();
    super.dispose();
  }

  void _commit() {
    final text = _ctrl.text.trim();
    if (text == _saved) {
      if (_wrong) setState(() => _wrong = false);
      return;
    }
    final n = int.tryParse(text);
    final ok = n != null && n >= widget.min && n <= widget.max;
    setState(() => _wrong = !ok);
    if (ok) widget.onSave(n);
  }

  @override
  Widget build(BuildContext context) {
    final range = L10n.t('taskloop_int_range',
        {'min': '${widget.min}', 'max': '${widget.max}'});
    return Padding(
      padding: const EdgeInsets.only(bottom: 12),
      child: TextField(
        controller: _ctrl,
        focusNode: _focus,
        keyboardType: TextInputType.number,
        decoration: InputDecoration(
          labelText: widget.label,
          helperText: range,
          errorText: _wrong ? range : null,
          border: const OutlineInputBorder(),
          isDense: true,
        ),
        onSubmitted: (_) => _commit(),
      ),
    );
  }
}

/// The step-granularity picker (a label plus 3 ChoiceChips) — extracted
/// from _TaskLoopTabState._granularity as its own public, standalone
/// widget so it can be pumped and measured in isolation in tests, without
/// the rest of the tab's unrelated widgets (dropdowns, other panels) also
/// needing to fit the same narrow test viewport.
///
/// Wrap, not Row: a Row of a label plus 3 localized ChoiceChips fits in
/// English but can overflow once Turkish's longer chip labels ("hibrit",
/// "literal") push the total width past the tab's content area — the same
/// class of bug the auth gate footer had (see AGENTS.md's Flutter
/// Gotchas). Wrap lets the chips flow onto a second line instead of
/// throwing a RenderFlex overflow (O12).
class TaskLoopGranularityRow extends StatelessWidget {
  final ThemeColors color;
  final String value;
  final bool enabled;
  final void Function(String key) onSelect;

  const TaskLoopGranularityRow({
    super.key,
    required this.color,
    required this.value,
    required this.enabled,
    required this.onSelect,
  });

  static const _options = {
    'intent': 'taskloop_gran_intent',
    'literal': 'taskloop_gran_literal',
    'hybrid': 'taskloop_gran_hybrid',
  };

  @override
  Widget build(BuildContext context) {
    return Wrap(
      crossAxisAlignment: WrapCrossAlignment.center,
      spacing: 6,
      runSpacing: 6,
      children: [
        Padding(
          padding: const EdgeInsets.only(right: 6),
          child: Text(L10n.t('taskloop_granularity'),
              style: TextStyle(fontSize: 13, color: color.textSecondary)),
        ),
        ..._options.entries.map((e) => ChoiceChip(
              label: Text(L10n.t(e.value)),
              selected: value == e.key,
              onSelected: enabled ? (_) => onSelect(e.key) : null,
            )),
      ],
    );
  }
}
