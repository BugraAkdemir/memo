import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_markdown_plus/flutter_markdown_plus.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/api_client.dart' show AccountPermissions;
import '../core/friendly_error.dart';
import '../core/l10n.dart';
import '../core/theme.dart';
import '../models/routine.dart';
import '../models/routine_example.dart';
import '../providers/auth_gate_provider.dart';
import '../providers/chat_provider.dart';
import '../providers/gate_guard.dart';
import '../providers/permissions_provider.dart';
import '../providers/routine_notices_provider.dart';
import '../providers/settings_provider.dart' show prefsProvider;
import '../widgets/routine_form.dart';
import 'app_shell.dart' show activeTabProvider, routinesTabIndex;

class RoutinesScreen extends ConsumerStatefulWidget {
  const RoutinesScreen({super.key});

  @override
  ConsumerState<RoutinesScreen> createState() => _RoutinesScreenState();
}

class _RoutinesScreenState extends ConsumerState<RoutinesScreen> {
  final _textController = TextEditingController();
  List<Routine> _routines = [];
  bool _loading = true;
  bool _parsing = false;
  String? _error;

  /// What Memo understood, waiting for the person to correct and save it.
  Map<String, dynamic>? _draft;
  String _originalText = '';

  /// The ready-made routines are open although there are routines already.
  bool _showExamples = false;

  /// The routine that is being edited.
  String? _editing;

  /// The routines whose last result is open.
  final Set<String> _open = {};

  /// Loads again while the screen is looked at, sooner while one is running.
  Timer? _refresh;

  bool get _onScreen => ref.read(activeTabProvider) == routinesTabIndex;

  AccountPermissions get _may => readMyPermissions(ref.read(prefsProvider));

  /// The permission the signed-in account lacks to change or run a routine with
  /// these [choices], null when it may. The backend refuses the same: a run is a
  /// turn of the agent. Reading the list and deleting are always there.
  String? _lacks(RoutineChoices choices) {
    if (!_may.agent) return L10n.t('accounts_perm_agent');
    if (!_may.whatsapp && (choices.readsWhatsApp || choices.deliveryWhatsApp)) {
      return L10n.t('accounts_perm_whatsapp');
    }
    if (!_may.memory && choices.contextSourceType == 'insight') {
      return L10n.t('accounts_perm_memory');
    }
    if (!_may.calendar && choices.contextSourceType == 'calendar') {
      return L10n.t('accounts_perm_calendar');
    }
    return null;
  }

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _refresh?.cancel();
    _textController.dispose();
    super.dispose();
  }

  Future<void> _load({bool silent = false}) async {
    _refresh?.cancel();
    // BUG-ONB11: this screen sits in AppShell's IndexedStack, so initState
    // runs once at app start — while the auth gate is still up on a gated
    // backend. That single attempt 401s and parks a permanent "Rutinler
    // yüklenemedi" here. Wait for the gate instead; build()'s listener calls
    // back once it opens.
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _error = null;
      });
      return;
    }
    if (!silent) setState(() => _loading = true);
    try {
      final raw = await ref.read(apiClientProvider).getRoutines();
      if (!mounted) return;
      setState(() {
        _routines = raw.map(Routine.fromJson).whereType<Routine>().toList();
        _loading = false;
        if (!silent) _error = null;
      });
      if (_onScreen) _markSeen();
    } catch (e) {
      if (!mounted) return;
      if (!silent) {
        setState(() {
          _routines = []; // else those of the account before would stay
          _loading = false;
          _error = L10n.t('routines_load_error', {'e': FriendlyError.describeGeneric(e)});
        });
      }
    }
    _refresh?.cancel();
    final running = _routines.any((r) => r.running);
    if (running || _onScreen) {
      _refresh = Timer(Duration(seconds: running ? 3 : 30), () => _load(silent: true));
    }
  }

  /// What is on this screen need not be said on a card any more: a failure is
  /// written on its routine, a new result is opened.
  void _markSeen() {
    final news = _routines.where((r) => r.notice.isNotEmpty).toList();
    if (news.isEmpty) return;
    setState(() => _open.addAll(news.where((r) => r.notice == 'ready').map((r) => r.id)));
    final api = ref.read(apiClientProvider);
    unawaited(() async {
      try {
        for (final r in news) {
          await api.routineNoticeSeen(r.id);
        }
        if (mounted) ref.invalidate(routineNoticesProvider);
      } catch (e) {
        debugPrint('routines: seen: ${FriendlyError.describeGeneric(e)}');
      }
    }());
  }

  Future<void> _parse() async {
    final text = _textController.text.trim();
    if (text.isEmpty || _parsing) return;
    setState(() {
      _parsing = true;
      _error = null;
    });
    try {
      final draft = await ref.read(apiClientProvider).parseRoutineText(text);
      if (!mounted) return;
      setState(() {
        _draft = draft;
        _originalText = text;
        _editing = null;
        _parsing = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _parsing = false;
        _error = L10n.t('routines_parse_error', {'e': FriendlyError.describeGeneric(e)});
      });
    }
  }

  void _start(RoutineExample example) {
    final draft = example.toDraft();
    setState(() {
      _draft = draft;
      _originalText = draft['prompt'] as String;
      _editing = null;
      _showExamples = false;
      _error = null;
    });
  }

  /// Throws when it did not work; the form shows it.
  Future<void> _create(Map<String, dynamic> draft, RoutineChoices choices) async {
    final created = await ref.read(apiClientProvider).createRoutine(
          originalText: _originalText,
          draft: choices.toDraft(draft),
          whatsAppTargetJid: choices.targetJid,
          autoApproveTools: choices.autoApproveTools,
        );
    if (!mounted) return;
    _textController.clear();
    setState(() => _draft = null);
    _sayNextRun(created);
    await _load(silent: true);
  }

  Future<void> _saveEdit(Routine r, RoutineChoices choices) async {
    final updated = await ref.read(apiClientProvider).updateRoutine(choices.toUpdate(r.id));
    if (!mounted) return;
    setState(() => _editing = null);
    _sayNextRun(updated);
    await _load(silent: true);
  }

  void _sayNextRun(Map<String, dynamic> saved) {
    final next = Routine.fromJson(saved)?.nextRun;
    if (next == null) return;
    ScaffoldMessenger.maybeOf(context)?.showSnackBar(
      SnackBar(content: Text(L10n.t('routines_saved_next', {'when': routineWhen(next)}))),
    );
  }

  Future<void> _attempt(String errorKey, Future<void> Function() action) async {
    try {
      await action();
      if (!mounted) return;
      setState(() => _error = null);
      await _load(silent: true);
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = L10n.t(errorKey, {'e': FriendlyError.describeGeneric(e)}));
    }
  }

  Future<void> _toggleEnabled(Routine r) => _attempt(
        'routines_update_error',
        () => ref.read(apiClientProvider).updateRoutine({'id': r.id, 'enabled': !r.enabled}),
      );

  Future<void> _runNow(Routine r) => _attempt('routines_run_error', () async {
        await ref.read(apiClientProvider).runRoutineNow(r.id);
        _open.add(r.id);
      });

  Future<void> _delete(Routine r) async {
    final sure = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(L10n.t('routines_delete_title')),
        content: Text(r.choices.prompt),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: Text(L10n.t('cancel')),
          ),
          FilledButton(
            style: FilledButton.styleFrom(backgroundColor: MemoTheme.red),
            onPressed: () => Navigator.pop(ctx, true),
            child: Text(L10n.t('delete')),
          ),
        ],
      ),
    );
    if (sure != true || !mounted) return;
    await _attempt(
      'routines_delete_error',
      () => ref.read(apiClientProvider).deleteRoutine(r.id),
    );
  }

  @override
  Widget build(BuildContext context) {
    // The other half of BUG-ONB11: initState's attempt was skipped while
    // the gate was up, so this is what actually loads the list once the
    // user gets in. Same shape as chat_screen.dart's gate listener.
    ref.listen<AsyncValue<AuthGateInfo>>(authGateProvider, (prev, next) {
      if (authGateBlocked(prev?.valueOrNull) &&
          !authGateBlocked(next.valueOrNull)) {
        _load();
      }
    });
    ref.listen<int>(activeTabProvider, (prev, next) {
      if (next == routinesTabIndex && prev != next) _load(silent: true);
    });
    final c = MemoTheme.of(context);
    final draft = _draft;
    final mayCreate = _may.agent;
    final examples = [
      for (final e in routineExamples)
        if (_lacks(RoutineChoices.fromDraft(e.toDraft())) == null) e,
    ];
    // Not a ListView: that one drops what is out of sight, and with it whatever
    // was changed in an open form.
    return SingleChildScrollView(
      padding: const EdgeInsets.all(24),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Padding(
            padding: EdgeInsets.only(left: MemoTheme.menuInset(context)),
            child: Text(L10n.t('routines_title'),
                style: TextStyle(fontSize: 22, fontWeight: FontWeight.w600, color: c.textMain)),
          ),
          const SizedBox(height: 4),
          Text(
            mayCreate
                ? L10n.t('routines_example')
                : L10n.t('routines_needs_agent', {'perm': L10n.t('accounts_perm_agent')}),
            style: TextStyle(fontSize: 13, color: c.textSecondary),
          ),
          const SizedBox(height: 16),
          if (mayCreate)
            Row(
              children: [
                Expanded(
                  child: TextField(
                    controller: _textController,
                    decoration: InputDecoration(
                      hintText: L10n.t('routines_hint'),
                      border: const OutlineInputBorder(),
                    ),
                    onSubmitted: (_) => _parse(),
                  ),
                ),
                const SizedBox(width: 12),
                FilledButton(
                  onPressed: _parsing ? null : _parse,
                  child: _parsing
                      ? const SizedBox(width: 16, height: 16, child: CircularProgressIndicator(strokeWidth: 2))
                      : Text(L10n.t('send')),
                ),
              ],
            ),
          if (_error != null) ...[
            const SizedBox(height: 8),
            Text(_error!, style: TextStyle(color: MemoTheme.red)),
          ],
          if (draft != null) ...[
            const SizedBox(height: 16),
            RoutineForm(
              key: ObjectKey(draft),
              initial: RoutineChoices.fromDraft(draft),
              showAutoApprove: draft['needs_agent_mode'] == true,
              notConnected: [
                if (draft['not_connected'] case final List<dynamic> asked)
                  ...asked.whereType<String>(),
              ],
              onSave: (choices) => _create(draft, choices),
              onCancel: () => setState(() => _draft = null),
            ),
          ],
          const SizedBox(height: 24),
          if (_loading)
            const Center(child: CircularProgressIndicator())
          else ...[
            if (_routines.isEmpty && draft == null && examples.isNotEmpty)
              ..._examples(c, examples, L10n.t('routines_examples_empty')),
            for (final r in _routines)
              Padding(
                // Something that appears above must not move the form elsewhere.
                key: ValueKey(r.id),
                padding: const EdgeInsets.only(bottom: 10),
                child: _editing == r.id
                    ? RoutineForm(
                        key: ValueKey('edit_${r.id}'),
                        initial: r.choices,
                        showAutoApprove: true,
                        onSave: (choices) => _saveEdit(r, choices),
                        onCancel: () => setState(() => _editing = null),
                      )
                    : _tile(r, c),
              ),
            if (_routines.isNotEmpty && examples.isNotEmpty) ...[
              Align(
                alignment: Alignment.centerLeft,
                child: TextButton.icon(
                  onPressed: () => setState(() => _showExamples = !_showExamples),
                  icon: Icon(_showExamples ? Icons.expand_less : Icons.expand_more, size: 18),
                  label: Text(L10n.t('routines_examples')),
                ),
              ),
              if (_showExamples) ..._examples(c, examples, L10n.t('routines_examples_desc')),
            ],
          ],
        ],
      ),
    );
  }

  List<Widget> _examples(ThemeColors c, List<RoutineExample> examples, String intro) => [
        Text(intro, style: TextStyle(fontSize: 13, height: 1.4, color: c.textSecondary)),
        const SizedBox(height: 10),
        for (final example in examples)
          Padding(
            padding: const EdgeInsets.only(bottom: 10),
            child: Material(
              color: c.bgElement,
              shape: RoundedRectangleBorder(
                borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
                side: BorderSide(color: c.borderSoft),
              ),
              clipBehavior: Clip.antiAlias,
              child: InkWell(
                onTap: () => _start(example),
                child: Padding(
                  padding: const EdgeInsets.all(14),
                  child: Row(
                    children: [
                      Expanded(
                        child: Column(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            Text(example.title,
                                style: TextStyle(
                                    fontSize: 15,
                                    fontWeight: FontWeight.w500,
                                    color: c.textMain)),
                            const SizedBox(height: 2),
                            Text(example.description,
                                style: TextStyle(fontSize: 13, height: 1.35, color: c.textDim)),
                            const SizedBox(height: 2),
                            Text('${routineDaysText(example.weekdays)} ${example.time}',
                                style: TextStyle(fontSize: 13, height: 1.35, color: c.textDim)),
                          ],
                        ),
                      ),
                      const SizedBox(width: 8),
                      Icon(Icons.add, size: 18, color: MemoTheme.accent),
                    ],
                  ),
                ),
              ),
            ),
          ),
      ];

  Widget _tile(Routine r, ThemeColors c) {
    final dim = TextStyle(fontSize: 13, height: 1.35, color: c.textDim);
    final open = _open.contains(r.id) && r.lastContent.isNotEmpty;
    final sendsElsewhere = r.choices.deliveryWhatsApp || r.choices.deliveryTelegram;
    final next = r.nextRun, retry = r.nextAttemptAt, missed = r.missedAt;
    final triedAt = r.lastAttemptAt, contentAt = r.lastContentAt;
    final lacks = _lacks(r.choices);
    return Container(
      padding: const EdgeInsets.fromLTRB(14, 10, 8, 8),
      decoration: BoxDecoration(
        color: c.bgElement,
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
        border: Border.all(color: c.borderSoft),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Expanded(
                child: Padding(
                  padding: const EdgeInsets.only(top: 6),
                  child: Text(
                    r.choices.prompt,
                    maxLines: 4,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                        fontSize: 15, fontWeight: FontWeight.w500, color: c.textMain),
                  ),
                ),
              ),
              Semantics(
                label: r.choices.prompt,
                child: Switch(
                  value: r.enabled,
                  activeThumbColor: MemoTheme.accent,
                  onChanged: lacks == null ? (_) => _toggleEnabled(r) : null,
                ),
              ),
            ],
          ),
          const SizedBox(height: 2),
          Text('${r.scheduleText} · ${r.channelsText}', style: dim),
          if (r.choices.readsWhatsApp && r.choices.sourceName.isNotEmpty)
            Text(L10n.t('routines_reads', {'chat': r.choices.sourceName}), style: dim),
          if (next != null)
            Text(L10n.t('routines_next', {'when': routineWhen(next)}), style: dim)
          else if (!r.enabled)
            Text(L10n.t('routines_paused'), style: dim),
          if (lacks != null && _may.agent) // else it is said above the list
            Text(L10n.t('routines_needs_permission', {'perm': lacks}), style: dim),
          if (r.running)
            Padding(
              padding: const EdgeInsets.only(top: 6),
              child: Row(
                children: [
                  const SizedBox(
                      width: 14, height: 14, child: CircularProgressIndicator(strokeWidth: 2)),
                  const SizedBox(width: 8),
                  Text(L10n.t('routines_running'), style: dim),
                ],
              ),
            )
          else if (r.lastError.isNotEmpty) ...[
            const SizedBox(height: 6),
            Text(
              L10n.t('routines_failed_at', {
                'when': triedAt == null ? '' : routineWhen(triedAt),
                'e': r.lastError,
              }),
              style: TextStyle(fontSize: 13, height: 1.35, color: MemoTheme.red),
            ),
            if (retry != null)
              Text(L10n.t('routines_retry_at', {'when': routineWhen(retry)}), style: dim),
          ] else if (missed != null) ...[
            const SizedBox(height: 6),
            Text(
              L10n.t('routines_missed', {'when': routineWhen(missed)}),
              style: dim.copyWith(color: MemoTheme.warningOrange),
            ),
          ],
          const SizedBox(height: 4),
          Wrap(
            spacing: 2,
            children: [
              if (r.lastContent.isNotEmpty)
                TextButton.icon(
                  onPressed: () => setState(() => open ? _open.remove(r.id) : _open.add(r.id)),
                  icon: Icon(open ? Icons.expand_less : Icons.expand_more, size: 18),
                  label: Text(contentAt == null
                      ? L10n.t('routines_last_result')
                      : '${L10n.t('routines_last_result')} · ${routineWhen(contentAt)}'),
                ),
              if (lacks == null) ...[
                TextButton(
                  onPressed: r.running ? null : () => _runNow(r),
                  child: Text(L10n.t(sendsElsewhere ? 'routines_run_and_send' : 'routines_run_now')),
                ),
                TextButton(
                  onPressed: () => setState(() {
                    _editing = r.id;
                    _draft = null;
                  }),
                  child: Text(L10n.t('edit')),
                ),
              ],
              TextButton(
                onPressed: () => _delete(r),
                child: Text(L10n.t('delete')),
              ),
            ],
          ),
          if (open)
            Padding(
              padding: const EdgeInsets.fromLTRB(4, 4, 10, 8),
              child: MarkdownBody(
                data: r.lastContent,
                selectable: true,
                styleSheet: MarkdownStyleSheet.fromTheme(Theme.of(context)).copyWith(
                  p: TextStyle(fontSize: 14, height: 1.5, color: c.textMain),
                ),
              ),
            ),
        ],
      ),
    );
  }
}
