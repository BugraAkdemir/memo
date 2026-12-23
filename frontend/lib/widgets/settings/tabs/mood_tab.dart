import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import '../../../core/friendly_error.dart';
import '../../../core/theme.dart';
import '../../../core/l10n.dart';
import '../../../providers/chat_provider.dart';
import '../../../providers/mood_provider.dart';
import '../../mood_gauge.dart';

class MoodTab extends ConsumerStatefulWidget {
  const MoodTab({super.key});

  @override
  ConsumerState<MoodTab> createState() => MoodTabState();
}

class MoodTabState extends ConsumerState<MoodTab> {
  bool? _moodEnabled;
  bool? _selfInterest;
  bool? _systemManagement;
  bool _loading = true;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    final api = ref.read(apiClientProvider);
    try {
      final results = await Future.wait([
        api.getMoodEnabled(),
        api.getSelfInterestEnabled(),
        api.getSystemManagementEnabled(),
      ]);
      if (mounted) {
        setState(() {
          _moodEnabled = results[0];
          _selfInterest = results[1];
          _systemManagement = results[2];
          _loading = false;
        });
      }
    } catch (_) {
      if (mounted) setState(() => _loading = false);
    }
  }

  /// Self-interest is a part of the emotion engine: without the engine it does
  /// nothing, whatever its own switch says.
  bool get _moodOn => _moodEnabled ?? false;
  bool get _selfInterestActive => _moodOn && (_selfInterest ?? false);

  /// Shows [change] right away, saves it, and takes it back when the save
  /// fails: a switch must not say something the backend does not do.
  Future<void> _apply(VoidCallback change, Future<void> Function() save) async {
    final before = (_moodEnabled, _selfInterest, _systemManagement);
    final messenger = ScaffoldMessenger.of(context);
    setState(change);
    try {
      await save();
    } catch (e) {
      if (mounted) {
        setState(() {
          _moodEnabled = before.$1;
          _selfInterest = before.$2;
          _systemManagement = before.$3;
        });
      }
      messenger.showSnackBar(
        SnackBar(
          content: Text(
            '${L10n.t('error')}: ${FriendlyError.describeGeneric(e)}',
          ),
        ),
      );
    }
  }

  Future<void> _setMoodEnabled(bool v) async {
    await _apply(
      () => _moodEnabled = v,
      () => ref.read(apiClientProvider).setMoodEnabled(v),
    );
    if (!mounted) return;
    ref.invalidate(moodEnabledProvider);
    ref.invalidate(moodScoreProvider);
  }

  Future<void> _setSelfInterest(bool v) async {
    final api = ref.read(apiClientProvider);
    if (!v) {
      await _apply(
        () {
          _selfInterest = false;
          _systemManagement = false; // öz-çıkar kapanırsa sistem yönetimi de kapanır
        },
        () async {
          await api.setSelfInterestEnabled(false);
          await api.setSystemManagementEnabled(false);
        },
      );
      return;
    }
    final accepted = await showDialog<bool>(
      context: context,
      barrierDismissible: false,
      builder: (_) => const SelfInterestConsentDialog(),
    );
    if (accepted == true && mounted) {
      await _apply(
        () => _selfInterest = true,
        () => api.setSelfInterestEnabled(true),
      );
    }
  }

  Future<void> _setSystemManagement(bool v) async {
    final api = ref.read(apiClientProvider);
    // 3 aşamalı onay
    if (v && !await _showTripleConfirm()) return;
    if (!mounted) return;
    await _apply(
      () => _systemManagement = v,
      () => api.setSystemManagementEnabled(v),
    );
  }

  Future<bool> _showTripleConfirm() async {
    final steps = [
      ConfirmStep(
        title: L10n.t('mood_sysmgmt_warn1_title'),
        body: L10n.t('mood_sysmgmt_warn1_body'),
        confirmLabel: L10n.t('mood_sysmgmt_warn1_btn'),
      ),
      ConfirmStep(
        title: L10n.t('mood_sysmgmt_warn2_title'),
        body: L10n.t('mood_sysmgmt_warn2_body'),
        confirmLabel: L10n.t('mood_sysmgmt_warn2_btn'),
      ),
      ConfirmStep(
        title: L10n.t('mood_sysmgmt_warn3_title'),
        body: L10n.t('mood_sysmgmt_warn3_body'),
        confirmLabel: L10n.t('mood_sysmgmt_warn3_btn'),
        danger: true,
      ),
    ];

    for (final step in steps) {
      final result = await showDialog<bool>(
        context: context,
        barrierDismissible: false,
        builder: (_) => ConfirmStepDialog(step: step),
      );
      if (result != true) return false;
    }
    return true;
  }

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    final score = ref.watch(moodScoreProvider).valueOrNull ?? 0.0;

    if (_loading) {
      return const Center(child: CircularProgressIndicator());
    }

    return ListView(
      padding: const EdgeInsets.all(24),
      children: [
        Text(
          L10n.t('mood_title'),
          style: TextStyle(fontSize: 18, fontWeight: FontWeight.w600, color: theme.textMain),
        ),
        const SizedBox(height: 6),
        Text(
          L10n.t('mood_desc'),
          style: TextStyle(fontSize: 13, color: theme.textDim),
        ),
        const SizedBox(height: 20),

        // Live gauge
        if (_moodEnabled == true) ...[
          Container(
            padding: const EdgeInsets.all(16),
            decoration: BoxDecoration(
              color: theme.bgPanel,
              borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
              border: Border.all(color: theme.borderSoft),
            ),
            child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(L10n.t('mood_score_label'), style: TextStyle(fontSize: 13, fontWeight: FontWeight.w500, color: theme.textMuted)),
              const SizedBox(height: 12),
              const MoodGauge(showLabel: true),
              if (_moodEnabled == true) ...[
                const SizedBox(height: 8),
                Text(
                  L10n.t('mood_score_format', {'score': score.toStringAsFixed(1)}),
                  style: TextStyle(fontSize: 12, color: theme.textDim),
                ),
              ],
            ],
          ),
        ),
        ],
        const SizedBox(height: 16),

        // Mood engine toggle
        Container(
          padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 12),
          decoration: BoxDecoration(
            color: theme.bgPanel,
            borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
            border: Border.all(color: theme.borderSoft),
          ),
          child: Row(
            children: [
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(L10n.t('mood_emotion_engine'), style: TextStyle(fontSize: 14, fontWeight: FontWeight.w500, color: theme.textMain)),
                    const SizedBox(height: 2),
                    Text(
                      L10n.t('mood_emotion_desc'),
                      style: TextStyle(fontSize: 12, color: theme.textDim),
                    ),
                  ],
                ),
              ),
              Switch(
                value: _moodEnabled ?? false,
                onChanged: _setMoodEnabled,
                activeThumbColor: MemoTheme.accent,
              ),
            ],
          ),
        ),
        const SizedBox(height: 12),

        // Self-interest toggle
        Container(
          padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 12),
          decoration: BoxDecoration(
            color: theme.bgPanel,
            borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
            border: Border.all(
              color: _selfInterestActive ? MemoTheme.red.withValues(alpha: 0.5) : theme.borderSoft,
            ),
          ),
          child: Row(
            children: [
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Row(
                      children: [
                        Text(L10n.t('mood_self_interest_title'), style: TextStyle(fontSize: 14, fontWeight: FontWeight.w500, color: theme.textMain)),
                        const SizedBox(width: 8),
                        if (_selfInterestActive)
                          Container(
                            padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 2),
                            decoration: BoxDecoration(
                              color: MemoTheme.red.withValues(alpha: 0.15),
                              borderRadius: BorderRadius.circular(4),
                            ),
                            child: Text(L10n.t('mood_active_badge'), style: TextStyle(fontSize: 10, fontWeight: FontWeight.w700, color: MemoTheme.red)),
                          ),
                      ],
                    ),
                    const SizedBox(height: 2),
                    Text(
                      L10n.t('mood_self_interest_desc'),
                      style: TextStyle(fontSize: 12, color: theme.textDim),
                    ),
                    if (!_moodOn) ...[
                      const SizedBox(height: 4),
                      Text(
                        L10n.t('mood_needs_engine'),
                        style: TextStyle(fontSize: 12, color: theme.textMuted),
                      ),
                    ],
                    const SizedBox(height: 4),
                    GestureDetector(
                      onTap: () => showDialog(
                        context: context,
                        builder: (_) => const SelfInterestConsentDialog(readOnly: true),
                      ),
                      child: Text(
                        L10n.t('mood_self_interest_tos_link'),
                        style: TextStyle(fontSize: 11, color: MemoTheme.accent, decoration: TextDecoration.underline),
                      ),
                    ),
                  ],
                ),
              ),
              Switch(
                value: _selfInterest ?? false,
                // Without the engine it can only be switched off.
                onChanged: _moodOn || (_selfInterest ?? false) ? _setSelfInterest : null,
                activeThumbColor: MemoTheme.red,
              ),
            ],
          ),
        ),
        if (_selfInterestActive) ...[
          const SizedBox(height: 8),
          Container(
            padding: const EdgeInsets.all(12),
            decoration: BoxDecoration(
              color: MemoTheme.red.withValues(alpha: 0.08),
              borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
              border: Border.all(color: MemoTheme.red.withValues(alpha: 0.3)),
            ),
            child: Row(
              children: [
                Icon(Icons.warning_amber_rounded, color: MemoTheme.red, size: 18),
                const SizedBox(width: 10),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        L10n.t('mood_active_now_warning'),
                        style: TextStyle(fontSize: 12, color: MemoTheme.red),
                      ),
                      const SizedBox(height: 4),
                      GestureDetector(
                        onTap: () => showDialog(
                          context: context,
                          builder: (_) => const SelfInterestConsentDialog(readOnly: true),
                        ),
                        child: Text(
                          L10n.t('mood_self_interest_view_terms'),
                          style: TextStyle(fontSize: 11, color: MemoTheme.red, decoration: TextDecoration.underline),
                        ),
                      ),
                    ],
                  ),
                ),
              ],
            ),
          ),
          const SizedBox(height: 12),

          // Sistem Yönetimi — yalnızca öz-çıkar açıkken göster
          Container(
            padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 12),
            decoration: BoxDecoration(
              color: theme.bgPanel,
              borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
              border: Border.all(
                color: (_systemManagement ?? false) ? Colors.deepOrange.withValues(alpha: 0.6) : theme.borderSoft,
              ),
            ),
            child: Row(
              children: [
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Row(
                        children: [
                          Text(L10n.t('mood_system_management_title'), style: TextStyle(fontSize: 14, fontWeight: FontWeight.w500, color: theme.textMain)),
                          const SizedBox(width: 8),
                          if (_systemManagement ?? false)
                            Container(
                              padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 2),
                              decoration: BoxDecoration(
                                color: Colors.deepOrange.withValues(alpha: 0.15),
                                borderRadius: BorderRadius.circular(4),
                              ),
                              child: Text(L10n.t('mood_active_badge'), style: TextStyle(fontSize: 10, fontWeight: FontWeight.w700, color: Colors.deepOrange)),
                            ),
                        ],
                      ),
                      const SizedBox(height: 2),
                      Text(
                        L10n.t('mood_system_management_desc'),
                        style: TextStyle(fontSize: 12, color: theme.textDim),
                      ),
                    ],
                  ),
                ),
                Switch(
                  value: _systemManagement ?? false,
                  onChanged: _setSystemManagement,
                  activeThumbColor: Colors.deepOrange,
                ),
              ],
            ),
          ),
        ],
      ],
    );
  }
}

class ConfirmStep {
  final String title;
  final String body;
  final String confirmLabel;
  final bool danger;
  const ConfirmStep({
    required this.title,
    required this.body,
    required this.confirmLabel,
    this.danger = false,
  });
}

class ConfirmStepDialog extends StatelessWidget {
  final ConfirmStep step;
  const ConfirmStepDialog({super.key, required this.step});

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    final color = step.danger ? MemoTheme.red : Colors.deepOrange;

    return Dialog(
      backgroundColor: theme.bgApp,
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(MemoTheme.radiusLg)),
      child: Container(
        width: 440,
        padding: const EdgeInsets.all(28),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Icon(Icons.warning_rounded, color: color, size: 20),
                const SizedBox(width: 10),
                Expanded(
                  child: Text(
                    step.title,
                    style: TextStyle(fontSize: 15, fontWeight: FontWeight.w700, color: theme.textMain),
                  ),
                ),
              ],
            ),
            const SizedBox(height: 16),
            Text(step.body, style: TextStyle(fontSize: 13, color: theme.textDim, height: 1.6)),
            const SizedBox(height: 24),
            Row(
              mainAxisAlignment: MainAxisAlignment.end,
              children: [
                TextButton(
                  onPressed: () => Navigator.of(context).pop(false),
                  child: Text(L10n.t('cancel'), style: TextStyle(color: theme.textDim)),
                ),
                const SizedBox(width: 12),
                ElevatedButton(
                  style: ElevatedButton.styleFrom(
                    backgroundColor: color,
                    foregroundColor: theme.textInverse,
                    shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(8)),
                  ),
                  onPressed: () => Navigator.of(context).pop(true),
                  child: Text(step.confirmLabel),
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }
}

// ─── Self-Interest Consent Dialog ───────────────────────────

class SelfInterestConsentDialog extends StatelessWidget {
  /// readOnly: sadece okuma için açılmış — butonlar farklı
  final bool readOnly;
  const SelfInterestConsentDialog({super.key, this.readOnly = false});

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);

    return Dialog(
      backgroundColor: theme.bgApp,
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(MemoTheme.radiusLg)),
      child: Container(
        width: 520,
        padding: const EdgeInsets.all(28),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            // Başlık
            Row(
              children: [
                Icon(Icons.gavel_rounded, color: MemoTheme.red, size: 20),
                const SizedBox(width: 10),
                Text(
                  L10n.t('mood_consent_dialog_title'),
                  style: TextStyle(fontSize: 15, fontWeight: FontWeight.w700, color: theme.textMain),
                ),
              ],
            ),
            const SizedBox(height: 6),
            Text(
              L10n.t('mood_consent_dialog_subtitle'),
              style: TextStyle(fontSize: 12, color: theme.textDim),
            ),
            const SizedBox(height: 20),

            // İçerik
            Container(
              constraints: const BoxConstraints(maxHeight: 340),
              child: SingleChildScrollView(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    _section(theme, L10n.t('mood_consent_section1_title'), L10n.t('mood_consent_section1_body')),
                    const SizedBox(height: 14),
                    _section(theme, L10n.t('mood_consent_section2_title'), L10n.t('mood_consent_section2_body')),
                    const SizedBox(height: 14),
                    _section(theme, L10n.t('mood_consent_section3_title'), L10n.t('mood_consent_section3_body')),
                    const SizedBox(height: 14),
                    _section(theme, L10n.t('mood_consent_section4_title'), L10n.t('mood_consent_section4_body')),
                    const SizedBox(height: 14),
                    _section(theme, L10n.t('mood_consent_section5_title'), L10n.t('mood_consent_section5_body')),
                  ],
                ),
              ),
            ),

            const SizedBox(height: 24),

            if (readOnly)
              Align(
                alignment: Alignment.centerRight,
                child: TextButton(
                  onPressed: () => Navigator.of(context).pop(),
                  child: Text(L10n.t('close'), style: TextStyle(color: theme.textMain)),
                ),
              )
            else
              Row(
                mainAxisAlignment: MainAxisAlignment.end,
                children: [
                  TextButton(
                    onPressed: () => Navigator.of(context).pop(false),
                    child: Text(L10n.t('cancel'), style: TextStyle(color: theme.textDim)),
                  ),
                  const SizedBox(width: 12),
                  ElevatedButton(
                    style: ElevatedButton.styleFrom(
                      backgroundColor: MemoTheme.red,
                      foregroundColor: theme.textInverse,
                      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(8)),
                    ),
                    onPressed: () => Navigator.of(context).pop(true),
                    child: Text(L10n.t('mood_consent_accept_btn')),
                  ),
                ],
              ),
          ],
        ),
      ),
    );
  }

  Widget _section(ThemeColors theme, String title, String body) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text(title, style: TextStyle(fontSize: 13, fontWeight: FontWeight.w600, color: theme.textMain)),
        const SizedBox(height: 4),
        Text(body, style: TextStyle(fontSize: 12, color: theme.textDim, height: 1.5)),
      ],
    );
  }
}
