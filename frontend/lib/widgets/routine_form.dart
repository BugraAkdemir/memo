import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/friendly_error.dart';
import '../core/l10n.dart';
import '../core/theme.dart';
import '../models/routine.dart';
import '../providers/chat_provider.dart';
import '../providers/permissions_provider.dart';
import '../providers/settings_provider.dart' show prefsProvider;

/// Everything about a routine a person can decide: what, when, on which days,
/// which WhatsApp chat it reads and where the result goes. Used to confirm what
/// Memo understood and to edit a saved routine.
class RoutineForm extends ConsumerStatefulWidget {
  const RoutineForm({
    super.key,
    required this.initial,
    required this.onSave,
    required this.onCancel,
    this.showAutoApprove = false,
    this.notConnected = const [],
  });

  final RoutineChoices initial;

  /// Throws when it did not work; the form stays and says why.
  final Future<void> Function(RoutineChoices) onSave;
  final VoidCallback onCancel;
  final bool showAutoApprove;

  /// Channels that were asked for but are not connected ('whatsapp', 'telegram').
  final List<String> notConnected;

  @override
  ConsumerState<RoutineForm> createState() => _RoutineFormState();
}

class _RoutineFormState extends ConsumerState<RoutineForm> {
  late final _prompt = TextEditingController(text: widget.initial.prompt);
  late (int, int)? _time = widget.initial.hourAndMinute;

  /// Every chosen day, all seven for "every day".
  late final Set<int> _days = widget.initial.weekdays.isEmpty
      ? routineDayOrder.toSet()
      : widget.initial.weekdays.toSet();
  late String _sourceJid = widget.initial.sourceJid;
  late String _targetJid = widget.initial.targetJid;
  late bool _whatsApp = widget.initial.deliveryWhatsApp;
  late bool _telegram = widget.initial.deliveryTelegram;
  late bool _autoApprove = widget.initial.autoApproveTools;

  RoutineChannels _channels = const RoutineChannels();
  bool _channelsKnown = false;

  /// Chat id to name, in the order of the chat list.
  Map<String, String> _chats = {};
  bool _saving = false;
  String? _error;

  @override
  void initState() {
    super.initState();
    _loadChannels();
  }

  @override
  void dispose() {
    _prompt.dispose();
    super.dispose();
  }

  Future<void> _loadChannels() async {
    final api = ref.read(apiClientProvider);
    var channels = const RoutineChannels();
    try {
      channels = RoutineChannels.fromJson(await api.getRoutineChannels());
    } catch (e) {
      debugPrint('routines: channels: ${FriendlyError.describeGeneric(e)}');
    }
    final chats = <String, String>{};
    if (channels.whatsApp || widget.initial.readsWhatsApp) {
      try {
        for (final chat in await api.getWhatsAppChats()) {
          if (chat is! Map) continue;
          final jid = chat['jid'], name = chat['display_name'];
          if (jid is! String || jid.isEmpty) continue;
          chats[jid] = name is String && name.isNotEmpty ? name : jid;
        }
      } catch (e) {
        debugPrint('routines: chats: ${FriendlyError.describeGeneric(e)}');
      }
    }
    if (!mounted) return;
    setState(() {
      _channels = channels;
      _channelsKnown = true;
      _chats = chats;
      // Unless somebody else is picked, the result is for the person who asked.
      if (_targetJid.isEmpty) _targetJid = channels.whatsAppSelfJid;
    });
  }

  String _sourceName() => _chats[_sourceJid] ?? widget.initial.sourceName;

  String _targetName() {
    if (_targetJid.isEmpty || _targetJid == _channels.whatsAppSelfJid) return '';
    return _chats[_targetJid] ??
        (_targetJid == widget.initial.targetJid ? widget.initial.targetName : '');
  }

  List<int> get _weekdays =>
      _days.length == 7 ? const [] : routineDayOrder.where(_days.contains).toList();

  Future<void> _pickTime() async {
    final now = _time ?? (9, 0);
    final picked = await showTimePicker(
      context: context,
      initialTime: TimeOfDay(hour: now.$1, minute: now.$2),
      builder: (context, child) => MediaQuery(
        data: MediaQuery.of(context).copyWith(alwaysUse24HourFormat: true),
        child: child!,
      ),
    );
    if (picked != null && mounted) setState(() => _time = (picked.hour, picked.minute));
  }

  String? _missing() {
    if (_prompt.text.trim().isEmpty) return L10n.t('routines_need_prompt');
    if (_time == null) return L10n.t('routines_need_time');
    if (widget.initial.readsWhatsApp && _sourceJid.isEmpty) {
      return L10n.t('routines_need_source');
    }
    if (_whatsApp && _targetJid.isEmpty) return L10n.t('routines_need_target');
    return null;
  }

  Future<void> _save() async {
    final missing = _missing();
    if (missing != null) {
      setState(() => _error = missing);
      return;
    }
    setState(() {
      _saving = true;
      _error = null;
    });
    try {
      await widget.onSave(RoutineChoices(
        prompt: _prompt.text.trim(),
        timeOfDay: _timeText,
        weekdays: _weekdays,
        contextSourceType: widget.initial.contextSourceType,
        sourceJid: _sourceJid,
        sourceName: _sourceName(),
        deliveryWhatsApp: _whatsApp,
        targetJid: _whatsApp ? _targetJid : '',
        targetName: _whatsApp ? _targetName() : '',
        deliveryTelegram: _telegram,
        autoApproveTools: _autoApprove,
      ));
    } catch (e) {
      if (mounted) {
        setState(() => _error =
            L10n.t('routines_save_error', {'e': FriendlyError.describeGeneric(e)}));
      }
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  String get _timeText {
    final t = _time;
    if (t == null) return '';
    return '${t.$1.toString().padLeft(2, '0')}:${t.$2.toString().padLeft(2, '0')}';
  }

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final dim = TextStyle(fontSize: 12.5, height: 1.35, color: c.textDim);
    return Container(
      padding: const EdgeInsets.all(16),
      decoration: BoxDecoration(
        color: c.bgElement,
        border: Border.all(color: c.borderSoft),
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            '${routineDaysText(_weekdays)} $_timeText',
            style: TextStyle(fontSize: 15, fontWeight: FontWeight.w600, color: c.textMain),
          ),
          const SizedBox(height: 10),
          TextField(
            controller: _prompt,
            minLines: 1,
            maxLines: 6,
            decoration: InputDecoration(
              labelText: L10n.t('routines_field_prompt'),
              border: const OutlineInputBorder(),
            ),
          ),
          const SizedBox(height: 12),
          Wrap(
            spacing: 6,
            runSpacing: 6,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              OutlinedButton.icon(
                onPressed: _pickTime,
                icon: const Icon(Icons.schedule_outlined, size: 18),
                label: Text(_time == null ? L10n.t('routines_pick_time') : _timeText),
              ),
              for (final day in routineDayOrder)
                FilterChip(
                  label: Text(routineDayName(day)),
                  showCheckmark: false,
                  selected: _days.contains(day),
                  onSelected: (on) => setState(() {
                    // A routine without a day would never run.
                    if (on) {
                      _days.add(day);
                    } else if (_days.length > 1) {
                      _days.remove(day);
                    }
                  }),
                ),
            ],
          ),
          if (widget.initial.readsWhatsApp) ...[
            const SizedBox(height: 14),
            Text(L10n.t('routines_read_from'),
                style: TextStyle(fontWeight: FontWeight.w500, color: c.textMain)),
            _chatPicker(
              value: _sourceJid,
              name: _sourceName(),
              onChanged: (jid) => setState(() => _sourceJid = jid),
            ),
            if (_channelsKnown && _chats.isEmpty)
              Text(L10n.t('routines_no_chats'), style: dim),
          ],
          const SizedBox(height: 14),
          Text(L10n.t('routines_send_to'),
              style: TextStyle(fontWeight: FontWeight.w500, color: c.textMain)),
          const SizedBox(height: 2),
          Text(L10n.t('routines_send_to_desc'), style: dim),
          const SizedBox(height: 6),
          Wrap(
            spacing: 8,
            runSpacing: 6,
            children: [
              // The backend refuses it to an account without that permission.
              if (readMyPermissions(ref.read(prefsProvider)).whatsapp)
                _channelChip(
                  label: 'WhatsApp',
                  connected: _channels.whatsApp,
                  selected: _whatsApp,
                  onSelected: (on) => setState(() => _whatsApp = on),
                ),
              _channelChip(
                label: 'Telegram',
                connected: _channels.telegram,
                selected: _telegram,
                onSelected: (on) => setState(() => _telegram = on),
              ),
            ],
          ),
          for (final channel in widget.notConnected)
            Padding(
              padding: const EdgeInsets.only(top: 6),
              child: Text(
                L10n.t('routines_asked_not_connected',
                    {'channel': channel == 'telegram' ? 'Telegram' : 'WhatsApp'}),
                style: dim.copyWith(color: MemoTheme.warningOrange),
              ),
            ),
          if (_whatsApp) ...[
            const SizedBox(height: 6),
            _chatPicker(
              value: _targetJid,
              name: _targetName(),
              selfJid: _channels.whatsAppSelfJid,
              onChanged: (jid) => setState(() => _targetJid = jid),
            ),
            if (_targetJid.isNotEmpty &&
                _channelsKnown &&
                _targetJid != _channels.whatsAppSelfJid)
              Text(
                L10n.t('routines_others_see'),
                style: dim.copyWith(color: MemoTheme.warningOrange),
              ),
          ],
          if (widget.showAutoApprove) ...[
            const SizedBox(height: 12),
            Row(
              children: [
                Expanded(child: Text(L10n.t('routines_auto_approve'), style: dim)),
                Switch(
                  value: _autoApprove,
                  activeThumbColor: MemoTheme.accent,
                  onChanged: (v) => setState(() => _autoApprove = v),
                ),
              ],
            ),
          ],
          if (_error != null) ...[
            const SizedBox(height: 10),
            Text(_error!, style: TextStyle(color: MemoTheme.red)),
          ],
          const SizedBox(height: 12),
          Wrap(
            spacing: 8,
            runSpacing: 6,
            children: [
              FilledButton(
                onPressed: _saving ? null : _save,
                child: Text(L10n.t('save')),
              ),
              TextButton(
                onPressed: _saving ? null : widget.onCancel,
                child: Text(L10n.t('routines_discard')),
              ),
            ],
          ),
        ],
      ),
    );
  }

  /// A channel that is not connected cannot be switched on, only off.
  Widget _channelChip({
    required String label,
    required bool connected,
    required bool selected,
    required ValueChanged<bool> onSelected,
  }) =>
      FilterChip(
        label: Text(connected || !_channelsKnown
            ? label
            : L10n.t('routines_not_connected', {'channel': label})),
        selected: selected,
        onSelected: connected || selected ? onSelected : null,
      );

  Widget _chatPicker({
    required String value,
    required String name,
    required ValueChanged<String> onChanged,
    String selfJid = '',
  }) {
    final entries = {
      if (selfJid.isNotEmpty) selfJid: L10n.t('routines_to_myself'),
      for (final e in _chats.entries)
        if (e.key != selfJid) e.key: e.value,
      // The saved chat may be missing from the list.
      if (value.isNotEmpty && value != selfJid && !_chats.containsKey(value))
        value: name.isEmpty ? value : name,
    };
    return DropdownButton<String>(
      value: value.isEmpty ? null : value,
      hint: Text(L10n.t('routines_pick_chat')),
      isExpanded: true,
      items: [
        for (final e in entries.entries)
          DropdownMenuItem(
            value: e.key,
            child: Text(e.value, overflow: TextOverflow.ellipsis),
          ),
      ],
      onChanged: (jid) {
        if (jid != null) onChanged(jid);
      },
    );
  }
}
