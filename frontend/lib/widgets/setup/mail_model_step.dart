import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../providers/chat_provider.dart';
import '../mail_reply_model_picker.dart';
import '../timezone_picker.dart';
import 'setup_widgets.dart';

/// Required once a mail account is connected and a provider can write replies:
/// pick the model that writes the drafts. Below it, one safe switch: prepare reply drafts for incoming mail.
/// Drafts only: nothing is ever sent without the owner approving it, because
/// every contact starts on the draft-only policy.
class SetupMailModelStep extends ConsumerStatefulWidget {
  final ThemeColors color;
  final bool modelSet;

  /// False while no provider could write a reply: then there is nothing to pick.
  final bool available;
  final ValueChanged<bool> onModelChanged;

  const SetupMailModelStep({
    super.key,
    required this.color,
    required this.modelSet,
    this.available = true,
    required this.onModelChanged,
  });

  @override
  ConsumerState<SetupMailModelStep> createState() => _SetupMailModelStepState();
}

class _SetupMailModelStepState extends ConsumerState<SetupMailModelStep> {
  Map<String, dynamic>? _prefs;
  int? _zoneOffset;
  bool _savingDrafts = false;
  String? _error;

  @override
  void initState() {
    super.initState();
    _loadPrefs();
  }

  Future<void> _loadPrefs() async {
    try {
      final state = await ref.read(apiClientProvider).getTwinState();
      if (mounted) {
        setState(() {
          _prefs = Map.of(state.preferences);
          _zoneOffset = state.timezoneOffset;
        });
      }
    } catch (_) {
      if (mounted) setState(() => _error = L10n.t('twin_failed'));
    }
  }

  bool get _draftsOn {
    final a = _prefs?['autonomy'];
    return a is Map && a['enabled'] == true && a['mail'] == true;
  }

  Future<void> _setDrafts(bool on) async {
    final prefs = _prefs;
    if (prefs == null) return;
    final next = Map<String, dynamic>.of(prefs);
    final autonomy = Map<String, dynamic>.of(
      (prefs['autonomy'] as Map?)?.cast<String, dynamic>() ?? const {},
    );
    autonomy['enabled'] = on;
    autonomy['mail'] = on;
    // Always the safe mode: a draft is prepared, never sent on its own.
    autonomy['mode'] = 'draft_only';
    next['autonomy'] = autonomy;
    await _savePrefs(next);
  }

  Future<void> _setTimezone(String zone) async {
    final prefs = _prefs;
    if (prefs == null) return;
    // The new zone's own offset is not known here.
    _zoneOffset = null;
    await _savePrefs({...prefs, ...timezonePreferences(zone)});
  }

  Future<void> _savePrefs(Map<String, dynamic> next) async {
    if (_savingDrafts) return;
    setState(() {
      _savingDrafts = true;
      _error = null;
    });
    try {
      await ref.read(apiClientProvider).callTwin('preferences', next);
      if (mounted) setState(() => _prefs = next);
    } catch (_) {
      if (mounted) setState(() => _error = L10n.t('mail_reply_save_failed'));
    } finally {
      if (mounted) setState(() => _savingDrafts = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.color;
    if (!widget.available) {
      return SetupCard(
        color: c,
        child: Text(
          L10n.t('setup_mail_model_unavailable'),
          key: const Key('setup_mail_model_unavailable'),
          style: TextStyle(color: c.textMain, fontSize: 13, height: 1.5),
        ),
      );
    }
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        SetupCard(
          color: c,
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(
                L10n.t('setup_mail_model_help'),
                style: TextStyle(color: c.textDim, fontSize: 12, height: 1.5),
              ),
              const SizedBox(height: 12),
              if (widget.modelSet)
                Row(
                  key: const Key('setup_mail_model_ready'),
                  children: [
                    Icon(
                      Icons.check_circle_outline,
                      size: 18,
                      color: MemoTheme.green,
                    ),
                    const SizedBox(width: 8),
                    Expanded(
                      child: Text(
                        L10n.t('setup_mail_model_ready'),
                        style: TextStyle(
                          color: MemoTheme.green,
                          fontSize: 13,
                        ),
                      ),
                    ),
                  ],
                )
              else
                Text(
                  L10n.t('setup_mail_model_required'),
                  key: const Key('setup_mail_model_required'),
                  style: TextStyle(
                    fontSize: 12,
                    color: MemoTheme.warningOrange,
                    height: 1.3,
                  ),
                ),
              const SizedBox(height: 12),
              MailReplyModelPicker(
                showSavedSnackBar: false,
                onSaved: (provider, model) => widget.onModelChanged(
                  provider.isNotEmpty && model.isNotEmpty,
                ),
              ),
            ],
          ),
        ),
        const SizedBox(height: 12),
        SetupPreferenceToggle(
          icon: Icons.drafts_outlined,
          title: L10n.t('setup_mail_drafts_title'),
          desc: L10n.t('setup_mail_drafts_desc'),
          value: _draftsOn,
          color: c,
          onChanged: _prefs == null || _savingDrafts ? null : _setDrafts,
        ),
        const SizedBox(height: 12),
        setupTimezoneCard(
          color: c,
          preferences: _prefs,
          offsetMinutes: _zoneOffset,
          enabled: _prefs != null && !_savingDrafts,
          onChanged: _setTimezone,
        ),
        if (_error != null)
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: Text(_error!, style: TextStyle(color: MemoTheme.red)),
          ),
      ],
    );
  }
}

/// The time zone card shared by the reply-model step and the briefing step:
/// both read times in the owner's zone.
Widget setupTimezoneCard({
  required ThemeColors color,
  required Map<String, dynamic>? preferences,
  required int? offsetMinutes,
  required bool enabled,
  required ValueChanged<String> onChanged,
}) {
  final c = color;
  return SetupCard(
    color: c,
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text(
          L10n.t('setup_timezone_title'),
          style: TextStyle(color: c.textMain, fontWeight: FontWeight.w600),
        ),
        const SizedBox(height: 4),
        Text(
          L10n.t('setup_timezone_desc'),
          style: TextStyle(color: c.textDim, fontSize: 12, height: 1.5),
        ),
        const SizedBox(height: 10),
        TimezonePicker(
          preferences: preferences ?? const {},
          offsetMinutes: offsetMinutes,
          enabled: enabled,
          onChanged: onChanged,
        ),
      ],
    ),
  );
}
