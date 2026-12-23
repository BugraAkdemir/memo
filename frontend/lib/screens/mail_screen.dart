import 'dart:async';

import 'package:flutter/material.dart';
import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:url_launcher/url_launcher.dart';

import '../core/friendly_error.dart';
import '../core/l10n.dart';
import '../utils/autonomy_reasons.dart';
import '../utils/mail_attachments.dart';
import '../core/theme.dart';
import '../models/mail.dart';
import '../widgets/delete_messages_dialog.dart';
import '../widgets/mail_connect_dialogs.dart';
import '../widgets/mail_security_dialog.dart';
import '../widgets/twin_dialog.dart';
import '../widgets/mail/mail_list_pane.dart';
import '../widgets/mail/mail_reader_pane.dart';
import '../widgets/mail_reply_draft.dart';
import '../providers/chat_provider.dart';
import '../providers/auth_gate_provider.dart';
import '../providers/gate_guard.dart';
import '../providers/mail_provider.dart';

class MailScreen extends ConsumerStatefulWidget {
  const MailScreen({super.key, this.isActive = true});

  final bool isActive;

  @override
  ConsumerState<MailScreen> createState() => _MailScreenState();
}

class _MailScreenState extends ConsumerState<MailScreen>
    with WidgetsBindingObserver {
  Timer? _statsTimer;
  Timer? _activityTimer;
  StreamSubscription<void>? _approvalChanges;
  CancelToken? _approvalCancelToken;
  bool _activityLoading = false;
  Map<String, dynamic>? _activity;
  bool _activityFailed = false;
  bool _activityDenied = false;
  bool _statsReloading = false;
  int _section = 0;
  String _replyFilter = 'pending';

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    _updateStatsTimer();
  }

  @override
  void didUpdateWidget(covariant MailScreen oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.isActive != widget.isActive) _updateStatsTimer();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    _updateStatsTimer();
  }

  void _updateStatsTimer() {
    _approvalChanges?.cancel();
    _approvalCancelToken?.cancel();
    _statsTimer?.cancel();
    _activityTimer?.cancel();
    final state = WidgetsBinding.instance.lifecycleState;
    if (!widget.isActive ||
        (state != null && state != AppLifecycleState.resumed)) {
      return;
    }
    _approvalCancelToken = CancelToken();
    _approvalChanges = ref
        .read(apiClientProvider)
        .twinChangeStream(cancelToken: _approvalCancelToken)
        .listen((_) => _reloadActivity(), onError: (Object _) {});
    _statsTimer = Timer.periodic(
      const Duration(seconds: 15),
      (_) => _reloadStats(),
    );
    _activityTimer = Timer.periodic(
      const Duration(seconds: 3),
      (_) => _reloadActivity(),
    );
    Future.microtask(_reloadActivity);
    Future.microtask(_reloadStats);
  }

  Future<void> _reloadStats() async {
    if (!mounted ||
        !widget.isActive ||
        _statsReloading ||
        authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
      return;
    }
    _statsReloading = true;
    try {
      await ref.read(mailStatsProvider.notifier).reload();
    } finally {
      _statsReloading = false;
    }
  }

  Future<void> _reloadActivity() async {
    if (!mounted ||
        !widget.isActive ||
        _activityLoading ||
        authGateBlocked(ref.read(authGateProvider).valueOrNull)) {
      return;
    }
    _activityLoading = true;
    try {
      final activity = await ref.read(apiClientProvider).getTwinActivity();
      if (mounted) {
        setState(() {
          _activity = activity;
          _activityFailed = false;
          _activityDenied = false;
        });
      }
    } catch (error) {
      if (mounted) {
        setState(() {
          _activityFailed = true;
          _activityDenied =
              error is DioException && error.response?.statusCode == 403;
          if (_activityDenied) _activity = null;
        });
      }
    } finally {
      _activityLoading = false;
    }
  }

  Future<void> _openReplySettings({String? contactId}) async {
    await showDialog<void>(
      context: context,
      builder: (_) => TwinDialog(
        initialTab: contactId == null ? 3 : 0,
        initialContactId: contactId,
      ),
    );
    if (mounted) await _reloadActivity();
  }

  Widget _replyActivity(String? accountId) {
    final settings = _activity?['settings'];
    final model = _activity?['reply_model'];
    final actions = _accountActions(accountId);
    final rawSender = _selectedDetail?.from.trim().toLowerCase() ?? '';
    final bracketAddress = RegExp(
      r'<([^<>]+)>',
    ).firstMatch(rawSender)?.group(1);
    final sender = (bracketAddress ?? rawSender).trim();
    final contacts = (_activity?['mail_contacts'] as List? ?? const [])
        .whereType<Map>();
    Map? selectedContact;
    for (final c in contacts) {
      if ((c['addresses'] as List? ?? const []).any(
        (a) => '$a'.toLowerCase() == sender,
      )) {
        selectedContact = c;
        break;
      }
    }
    final contactBlocked = selectedContact?['policy'] == 'never';
    final contactManual =
        selectedContact?['policy'] == 'default' &&
        settings is Map &&
        settings['mode'] == 'manual';
    // Keep concurrent generation visible even when a newer mail has completed.
    final preparing = actions
        .where((a) => a['state'] == 'preparing')
        .take(3)
        .toList();
    final visible = preparing.isNotEmpty ? preparing : actions.take(1).toList();
    final status = _activityFailed
        ? (_activityDenied
              ? 'mail_reply_access_denied'
              : 'mail_auto_unavailable')
        : settings is! Map
        ? 'mail_auto_loading'
        : settings['enabled'] != true || settings['mail'] != true
        ? 'mail_auto_disabled'
        : model is! Map ||
              (model['provider'] ?? '') == '' ||
              (model['model'] ?? '') == ''
        ? 'mail_auto_no_model'
        : 'mail_auto_ready';
    final c = MemoTheme.of(context);
    final ready = status == 'mail_auto_ready';
    final statusColor = ready
        ? MemoTheme.green
        : _activityFailed
        ? MemoTheme.red
        : c.textDim;
    final details = <Widget>[
      if (!_activityFailed && (contactBlocked || contactManual))
        Wrap(
          spacing: 8,
          crossAxisAlignment: WrapCrossAlignment.center,
          children: [
            Text(
              L10n.t(
                contactBlocked ? 'mail_contact_never' : 'mail_contact_manual',
              ),
              style: TextStyle(fontSize: 12, color: MemoTheme.red),
            ),
            TextButton.icon(
              style: TextButton.styleFrom(visualDensity: VisualDensity.compact),
              onPressed: () => _openReplySettings(
                contactId: selectedContact?['id'] as String?,
              ),
              icon: const Icon(Icons.person_outline, size: 16),
              label: Text(L10n.t('mail_contact_edit')),
            ),
          ],
        ),
      for (final a in visible) ...[
        if (a['state'] == 'preparing')
          const Padding(
            padding: EdgeInsets.symmetric(vertical: 4),
            child: LinearProgressIndicator(minHeight: 2),
          ),
        Wrap(
          spacing: 10,
          runSpacing: 2,
          children: [
            for (final part in [
              L10n.t('mail_auto_activity', {
                'recipient': '${a['recipient'] ?? ''}',
                'status': L10n.t(
                  a['state'] == 'preparing'
                      ? 'mail_auto_stage_${a['stage'] ?? 'analyzing'}'
                      : 'auto_state_${a['state']}',
                ),
              }),
              if (a['state'] == 'preparing') L10n.t('mail_auto_interrupted'),
              if (a['draft_saved'] == true) L10n.t('auto_saved'),
              if (a['mode'] == 'grace_period_auto') L10n.t('auto_candidate'),
              if (!const [
                'preparing',
                'pending',
                'sent',
                'sending',
                'send_uncertain',
              ].contains(a['state']))
                L10n.t(autonomyReasonKey(a['reason'])),
            ])
              Text(part, style: TextStyle(fontSize: 12, color: c.textDim)),
          ],
        ),
      ],
    ];
    return Container(
      margin: const EdgeInsets.only(top: 10),
      padding: const EdgeInsets.fromLTRB(12, 6, 6, 6),
      decoration: BoxDecoration(
        color: c.bgPanel,
        borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
        border: Border.all(color: c.borderSoft),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Icon(Icons.auto_awesome, size: 16, color: statusColor),
              const SizedBox(width: 8),
              Expanded(
                child: Text(
                  L10n.t(status),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 12.5, color: c.textSecondary),
                ),
              ),
              TextButton(
                style: TextButton.styleFrom(
                  visualDensity: VisualDensity.compact,
                ),
                onPressed: () => _openReplySettings(),
                child: Text(L10n.t('mail_auto_settings')),
              ),
            ],
          ),
          if (details.isNotEmpty)
            Padding(
              padding: const EdgeInsets.fromLTRB(24, 0, 8, 4),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: details,
              ),
            ),
        ],
      ),
    );
  }

  final TextEditingController _searchController = TextEditingController();

  List<MailMessageSummary> _messages = const [];
  bool _loadingInbox = false;
  String? _inboxError;
  bool _isSearchActive = false;

  int? _selectedSeqNum;
  MailMessageDetail? _selectedDetail;
  bool _loadingDetail = false;
  String? _detailError;

  bool _syncing = false;
  String? _lastLoadedAccountId;

  // Every request opens its own connection to the mail server, so answers come
  // back in any order. Only the one to the last question counts: a late answer
  // used to replace the open mail, and a reply went to the wrong person.
  int _listRequest = 0;
  int _detailRequest = 0;

  void _closeMessage() {
    _detailRequest++;
    _selectedSeqNum = null;
    _selectedDetail = null;
    _loadingDetail = false;
    _detailError = null;
  }

  void _showMessages(List<MailMessageSummary> messages) {
    _messages = messages;
    _loadingInbox = false;
    // The open mail can have another place in the new list.
    final uid = _selectedDetail?.uid ?? 0;
    if (uid > 0) {
      for (final m in messages) {
        if (m.uid == uid) _selectedSeqNum = m.seqNum;
      }
    }
  }

  @override
  void dispose() {
    _approvalChanges?.cancel();
    _approvalCancelToken?.cancel();
    _statsTimer?.cancel();
    _activityTimer?.cancel();
    WidgetsBinding.instance.removeObserver(this);
    _searchController.dispose();
    super.dispose();
  }

  void _toast(String message, {bool isError = false}) {
    if (!mounted) return;
    ScaffoldMessenger.of(context).showSnackBar(
      SnackBar(
        content: Text(message),
        backgroundColor: isError ? MemoTheme.red : null,
        behavior: SnackBarBehavior.floating,
      ),
    );
  }

  Future<void> _loadInbox(String accountId) async {
    final request = ++_listRequest;
    setState(() {
      _loadingInbox = true;
      _inboxError = null;
      _isSearchActive = false;
    });
    try {
      final res = await ref
          .read(apiClientProvider)
          .getMailInbox(accountId, limit: 30);
      if (!mounted || request != _listRequest) return;
      setState(() => _showMessages(res.messages));
    } catch (e) {
      if (!mounted || request != _listRequest) return;
      setState(() {
        _loadingInbox = false;
        _inboxError = FriendlyError.describeGeneric(e);
      });
    }
  }

  Future<void> _runSearch(String accountId) async {
    final q = _searchController.text.trim();
    if (q.isEmpty) {
      await _loadInbox(accountId);
      return;
    }
    final request = ++_listRequest;
    setState(() {
      _loadingInbox = true;
      _inboxError = null;
      _isSearchActive = true;
    });
    try {
      final list = await ref
          .read(apiClientProvider)
          .searchMail(accountId, q, limit: 30);
      if (!mounted || request != _listRequest) return;
      setState(() => _showMessages(list));
    } catch (e) {
      if (!mounted || request != _listRequest) return;
      setState(() {
        _loadingInbox = false;
        _inboxError = FriendlyError.describeGeneric(e);
      });
    }
  }

  Future<void> _selectMessage(String accountId, int seqNum) async {
    final request = ++_detailRequest;
    final uid = _messages.where((m) => m.seqNum == seqNum).firstOrNull?.uid ?? 0;
    setState(() {
      _selectedSeqNum = seqNum;
      _selectedDetail = null;
      _loadingDetail = true;
      _detailError = null;
    });
    try {
      final detail = await ref
          .read(apiClientProvider)
          .getMailMessage(accountId, seqNum, uid: uid);
      if (!mounted || request != _detailRequest) return;
      setState(() {
        _selectedDetail = detail;
        _loadingDetail = false;
      });
    } catch (e) {
      if (!mounted || request != _detailRequest) return;
      if (_errorCode(e) == 'mail_message_gone') {
        setState(_closeMessage);
        _toast(L10n.t('mail_message_gone'), isError: true);
        await _loadInbox(accountId);
        return;
      }
      setState(() {
        _loadingDetail = false;
        _detailError = FriendlyError.describeGeneric(e);
      });
    }
  }

  static String? _errorCode(Object e) {
    if (e is! DioException) return null;
    final data = e.response?.data;
    final code = data is Map ? data['error'] : null;
    return code is String ? code : null;
  }

  /// Saves an attachment where the person chooses. Types that are only looked at
  /// can be opened from there; Memo never starts anything a stranger sent.
  Future<void> _saveAttachment(
    String accountId,
    MailMessageDetail detail,
    MailAttachmentInfo attachment,
  ) async {
    if (attachment.size > maxMailAttachmentBytes) {
      _toast(L10n.t('mail_attachment_too_large'), isError: true);
      return;
    }
    final name = safeAttachmentName(attachment.filename);
    try {
      final bytes = await ref.read(apiClientProvider).downloadMailAttachment(
            accountId,
            detail.seqNum,
            attachment.partId.isNotEmpty ? attachment.partId : attachment.filename,
            uid: detail.uid,
          );
      if (!mounted) return;
      final saved = await ref.read(attachmentSaverProvider)(name, bytes);
      if (saved == null || !mounted) return; // cancelled
      final onDisk = saved.scheme == 'file';
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          content: Text(
            L10n.t('mail_attachment_saved', {'path': onDisk ? saved.toFilePath() : name}),
          ),
          behavior: SnackBarBehavior.floating,
          action: onDisk && canOpenAttachment(saved.path)
              ? SnackBarAction(
                  label: L10n.t('mail_attachment_open'),
                  onPressed: () => unawaited(launchUrl(saved)),
                )
              : null,
        ),
      );
    } catch (e) {
      _toast(
        L10n.t('mail_attachment_failed', {'err': FriendlyError.describeGeneric(e)}),
        isError: true,
      );
    }
  }

  Future<void> _triggerSync(String? activeAccountId) async {
    if (_syncing) return;
    setState(() => _syncing = true);
    try {
      await ref.read(mailStatsProvider.notifier).syncNow();
      if (activeAccountId != null && activeAccountId.isNotEmpty) {
        await _loadInbox(activeAccountId);
      }
      _toast(L10n.t('mail_sync_done'));
    } catch (e) {
      _toast(
        L10n.t('mail_error_prefix', {'err': FriendlyError.describeGeneric(e)}),
        isError: true,
      );
    } finally {
      if (mounted) setState(() => _syncing = false);
    }
  }

  Future<void> _openOAuthConnectDialog(String provider) async {
    final connected = await showDialog<bool>(
      context: context,
      barrierDismissible: false,
      builder: (ctx) => MailOAuthDialog(provider: provider),
    );
    if (connected == true && mounted) {
      await ref.read(mailAccountsProvider.notifier).reload();
      await ref.read(mailStatsProvider.notifier).reload();
      _toast(L10n.t('mail_oauth_connected'));
    }
  }

  Future<void> _openCustomConnectDialog() async {
    final connected = await showDialog<bool>(
      context: context,
      builder: (ctx) => const MailCustomConnectDialog(),
    );
    if (connected == true && mounted) {
      await ref.read(mailAccountsProvider.notifier).reload();
      await ref.read(mailStatsProvider.notifier).reload();
      _toast(L10n.t('mail_oauth_connected'));
    }
  }

  Future<void> _openComposeDialog({
    required String accountId,
    String initialTo = '',
    String initialSubject = '',
    String inReplyTo = '',
  }) async {
    await showDialog<void>(
      context: context,
      // A tap beside the window would throw away what was written.
      barrierDismissible: false,
      builder: (ctx) => _MailComposeDialog(
        accountId: accountId,
        initialTo: initialTo,
        initialSubject: initialSubject,
        inReplyTo: inReplyTo,
        onToast: _toast,
      ),
    );
  }

  Future<void> _confirmRemoveAccount(MailAccount account) async {
    final deleteMessages = await confirmDisconnect(
      context,
      title: L10n.t('mail_remove_confirm_title'),
      body: L10n.t('mail_remove_confirm_body', {'email': account.email}),
      checkbox: L10n.t('mail_remove_delete_messages'),
      action: L10n.t('delete'),
    );
    if (deleteMessages == null || !mounted) return;
    try {
      await ref
          .read(mailAccountsProvider.notifier)
          .removeAccount(account.id, deleteMessages: deleteMessages);
      if (!mounted) return;
      setState(() {
        _lastLoadedAccountId = null;
        _messages = const [];
        _listRequest++;
        _loadingInbox = false;
        _closeMessage();
      });
    } catch (e) {
      _toast(
        L10n.t('mail_error_prefix', {'err': FriendlyError.describeGeneric(e)}),
        isError: true,
      );
    }
  }

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final accountsAsync = ref.watch(mailAccountsProvider);
    final statsAsync = ref.watch(mailStatsProvider);
    final activeAccountId = ref.watch(activeMailAccountIdProvider);

    ref.listen<String?>(activeMailAccountIdProvider, (prev, next) {
      if (next != null && next.isNotEmpty && next != _lastLoadedAccountId) {
        _lastLoadedAccountId = next;
        _closeMessage();
        _messages = const []; // the other account's mails must not be clickable
        _loadInbox(next);
      }
    });

    if (activeAccountId != null &&
        activeAccountId.isNotEmpty &&
        _lastLoadedAccountId != activeAccountId &&
        !_loadingInbox) {
      _lastLoadedAccountId = activeAccountId;
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted) _loadInbox(activeAccountId);
      });
    }

    final accounts = accountsAsync.valueOrNull ?? const <MailAccount>[];
    final currentId =
        activeAccountId ?? (accounts.isNotEmpty ? accounts.first.id : null);
    final narrow = MediaQuery.sizeOf(context).width < 650;
    final readingOnPhone = narrow && _section == 0 && _selectedSeqNum != null;

    return Container(
      color: c.bgApp,
      padding: EdgeInsets.fromLTRB(
        narrow ? 12 : 22,
        narrow ? 12 : 18,
        narrow ? 12 : 22,
        narrow ? 12 : 18,
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          _buildHeader(c, accounts, currentId, narrow),
          // On phones an open mail gets the whole height; the back button in
          // the reader returns to the list with its stats and tabs.
          if (!readingOnPhone) ...[
            if (statsAsync.valueOrNull case final stats?)
              _buildStatsLine(c, stats),
            if (accounts.isNotEmpty) ...[
              const SizedBox(height: 14),
              _mailSections(currentId, narrow),
            ],
            if (_section == 0) _replyActivity(currentId),
          ],
          const SizedBox(height: 12),
          Expanded(
            child: accountsAsync.when(
              loading: () => const Center(
                child: CircularProgressIndicator(strokeWidth: 2),
              ),
              error: (err, _) => Center(
                child: Text(
                  L10n.t('mail_error_prefix', {
                    'err': FriendlyError.describeGeneric(err),
                  }),
                  style: TextStyle(color: MemoTheme.red),
                ),
              ),
              data: (acctList) {
                if (acctList.isEmpty) return _buildEmptyAccountsState(c);
                final id = currentId ?? acctList.first.id;
                if (_section == 1) return _buildReplyList(id);
                return _buildWorkspace(c, id);
              },
            ),
          ),
        ],
      ),
    );
  }

  List<Map<String, dynamic>> _accountActions(String? accountId) =>
      (_activity?['actions'] as List? ?? const [])
          .whereType<Map>()
          .where(
            (a) =>
                a['channel'] == 'mail' &&
                (accountId == null || a['account'] == accountId),
          )
          .map((a) => Map<String, dynamic>.from(a))
          .toList();

  Widget _mailSections(String? accountId, bool narrow) {
    final pending = _accountActions(
      accountId,
    ).where((a) => a['state'] == 'pending').length;
    final tabs = SegmentedButton<int>(
      showSelectedIcon: false,
      style: const ButtonStyle(visualDensity: VisualDensity.compact),
      segments: [
        ButtonSegment(
          value: 0,
          icon: const Icon(Icons.inbox_outlined, size: 18),
          label: Text(L10n.t('mail_inbox_tab')),
        ),
        ButtonSegment(
          value: 1,
          icon: Badge(
            isLabelVisible: pending > 0,
            label: Text('$pending'),
            child: const Icon(Icons.drafts_outlined, size: 18),
          ),
          label: Text(L10n.t('mail_replies_tab', {'n': '$pending'})),
        ),
      ],
      selected: {_section},
      onSelectionChanged: (v) => setState(() => _section = v.first),
    );
    if (_section != 0 || accountId == null) return Row(children: [tabs]);
    final search = _buildSearchField(accountId);
    if (narrow) {
      return Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Align(alignment: Alignment.centerLeft, child: tabs),
          const SizedBox(height: 10),
          search,
        ],
      );
    }
    return Row(
      children: [
        tabs,
        const Spacer(),
        SizedBox(width: 320, child: search),
      ],
    );
  }

  Widget _buildReplyList(String accountId) {
    final all = _accountActions(accountId);
    final actions = all
        .where(
          (a) =>
              _replyFilter == 'all' ||
              (_replyFilter == 'sent'
                  ? a['state'] == 'sent'
                  : !const [
                      'sent',
                      'cancelled',
                      'skipped',
                      'blocked',
                    ].contains(a['state'])),
        )
        .toList();
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Wrap(
          spacing: 8,
          runSpacing: 8,
          children: [
            for (final filter in ['pending', 'sent', 'all'])
              ChoiceChip(
                label: Text(L10n.t('mail_replies_filter_$filter')),
                selected: _replyFilter == filter,
                onSelected: (_) => setState(() => _replyFilter = filter),
              ),
            IconButton(
              tooltip: L10n.t('refresh'),
              onPressed: _activityLoading ? null : _reloadActivity,
              icon: const Icon(Icons.refresh),
            ),
          ],
        ),
        const SizedBox(height: 8),
        if (_activityFailed)
          Padding(
            padding: const EdgeInsets.all(12),
            child: Text(
              L10n.t(
                _activityDenied
                    ? 'mail_reply_access_denied'
                    : 'mail_auto_unavailable',
              ),
            ),
          ),
        Expanded(
          child: _activity == null && !_activityFailed
              ? const Center(child: CircularProgressIndicator())
              : actions.isEmpty
              ? Center(
                  child: Padding(
                    padding: const EdgeInsets.all(24),
                    child: Column(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        const Icon(Icons.drafts_outlined, size: 40),
                        const SizedBox(height: 12),
                        Text(
                          L10n.t('mail_replies_empty'),
                          style: Theme.of(context).textTheme.titleMedium,
                        ),
                        const SizedBox(height: 8),
                        Text(
                          L10n.t('mail_replies_help'),
                          textAlign: TextAlign.center,
                        ),
                      ],
                    ),
                  ),
                )
              : ListView(
                  children: [
                    for (final action in actions)
                      MailReplyDraftCard(
                        action: action,
                        onReview: () => showMailReplyDraft(
                          context,
                          action,
                          onChanged: _reloadActivity,
                        ),
                        onCancel: action['state'] == 'pending'
                            ? () => _cancelReply(action['id'] as String)
                            : null,
                      ),
                  ],
                ),
        ),
      ],
    );
  }

  Future<void> _cancelReply(String id) async {
    try {
      await ref.read(apiClientProvider).callTwin('cancel_action', {'id': id});
    } catch (_) {
      if (mounted) _toast(L10n.t('twin_failed'), isError: true);
    }
    if (mounted) await _reloadActivity();
  }

  Future<void> _addAccount() async {
    final provider = await showDialog<String>(
      context: context,
      builder: (context) => SimpleDialog(
        title: Text(L10n.t('mail_add_account')),
        children: [
          for (final type in ['google', 'microsoft', 'custom'])
            SimpleDialogOption(
              padding: const EdgeInsets.symmetric(horizontal: 24, vertical: 18),
              onPressed: () => Navigator.pop(context, type),
              child: Text(
                L10n.t(
                  type == 'google'
                      ? 'mail_connect_gmail'
                      : type == 'microsoft'
                      ? 'mail_connect_outlook'
                      : 'mail_connect_custom',
                ),
              ),
            ),
        ],
      ),
    );
    if (!mounted || provider == null) return;
    if (provider == 'custom') {
      await _openCustomConnectDialog();
    } else {
      await _openOAuthConnectDialog(provider);
    }
  }

  Widget _buildHeader(
    ThemeColors c,
    List<MailAccount> accounts,
    String? activeAccountId,
    bool narrow,
  ) {
    final hasAccount = activeAccountId != null && activeAccountId.isNotEmpty;
    final switcher = accounts.isEmpty
        ? null
        : _buildAccountSwitcher(c, accounts, activeAccountId);
    final row = Row(
      children: [
        SizedBox(width: MemoTheme.menuInset(context)),
        Text(
          L10n.t('mail_title'),
          style: TextStyle(
            fontSize: 22,
            fontWeight: FontWeight.w700,
            color: c.textMain,
          ),
        ),
        const SizedBox(width: 14),
        Expanded(
          child: switcher != null && !narrow
              ? Align(alignment: Alignment.centerLeft, child: switcher)
              : const SizedBox.shrink(),
        ),
        IconButton(
          tooltip: L10n.t(_syncing ? 'mail_syncing' : 'mail_sync_now'),
          onPressed: _syncing ? null : () => _triggerSync(activeAccountId),
          icon: _syncing
              ? const SizedBox(
                  width: 18,
                  height: 18,
                  child: CircularProgressIndicator(strokeWidth: 2),
                )
              : const Icon(Icons.sync),
        ),
        PopupMenuButton<String>(
          tooltip: L10n.t('mail_more_settings'),
          icon: const Icon(Icons.more_horiz),
          onSelected: (value) {
            if (value == 'replies') {
              _openReplySettings();
            } else if (value == 'contacts') {
              showDialog<void>(
                context: context,
                builder: (_) => const TwinDialog(),
              );
            } else {
              showDialog<void>(
                context: context,
                builder: (_) => const MailSecurityDialog(),
              );
            }
          },
          itemBuilder: (_) => [
            PopupMenuItem(
              value: 'replies',
              child: ListTile(
                dense: true,
                leading: const Icon(Icons.auto_awesome, size: 18),
                title: Text(L10n.t('mail_auto_settings')),
              ),
            ),
            PopupMenuItem(
              value: 'contacts',
              child: ListTile(
                dense: true,
                leading: const Icon(Icons.contacts_outlined, size: 18),
                title: Text(L10n.t('twin_contacts_tab')),
              ),
            ),
            PopupMenuItem(
              value: 'security',
              child: ListTile(
                dense: true,
                leading: const Icon(Icons.shield_outlined, size: 18),
                title: Text(L10n.t('mail_security_title')),
              ),
            ),
          ],
        ),
        if (hasAccount) ...[
          const SizedBox(width: 6),
          if (narrow)
            IconButton.filled(
              tooltip: L10n.t('mail_compose'),
              onPressed: () => _openComposeDialog(accountId: activeAccountId),
              icon: const Icon(Icons.edit_outlined),
            )
          else
            FilledButton.icon(
              onPressed: () => _openComposeDialog(accountId: activeAccountId),
              icon: const Icon(Icons.edit_outlined, size: 18),
              label: Text(L10n.t('mail_compose')),
            ),
        ],
      ],
    );
    if (switcher == null || !narrow) return row;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        row,
        const SizedBox(height: 8),
        Align(alignment: Alignment.centerLeft, child: switcher),
      ],
    );
  }

  /// Active account as a pill; the menu switches, adds or removes accounts.
  Widget _buildAccountSwitcher(
    ThemeColors c,
    List<MailAccount> accounts,
    String? activeAccountId,
  ) {
    final active = accounts.firstWhere(
      (a) => a.id == activeAccountId,
      orElse: () => accounts.first,
    );
    return PopupMenuButton<String>(
      tooltip: L10n.t('mail_connected_accounts'),
      position: PopupMenuPosition.under,
      onSelected: (value) {
        if (value == '__add') {
          _addAccount();
        } else if (value == '__remove') {
          _confirmRemoveAccount(active);
        } else {
          ref.read(activeMailAccountIdProvider.notifier).state = value;
        }
      },
      itemBuilder: (_) => [
        for (final acct in accounts)
          PopupMenuItem(
            value: acct.id,
            child: ListTile(
              dense: true,
              leading: Icon(
                acct.id == active.id
                    ? Icons.radio_button_checked
                    : Icons.radio_button_unchecked,
                size: 18,
                color: acct.id == active.id ? MemoTheme.accent : null,
              ),
              title: Text(acct.email, overflow: TextOverflow.ellipsis),
            ),
          ),
        const PopupMenuDivider(),
        PopupMenuItem(
          value: '__add',
          child: ListTile(
            dense: true,
            leading: const Icon(Icons.person_add_outlined, size: 18),
            title: Text(L10n.t('mail_add_account')),
          ),
        ),
        PopupMenuItem(
          value: '__remove',
          child: ListTile(
            dense: true,
            leading: Icon(
              Icons.person_remove_outlined,
              size: 18,
              color: MemoTheme.red,
            ),
            title: Text(L10n.t('mail_remove_account')),
          ),
        ),
      ],
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 7),
        decoration: BoxDecoration(
          color: c.bgPanel,
          borderRadius: BorderRadius.circular(999),
          border: Border.all(color: c.borderSoft),
        ),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Container(
              width: 7,
              height: 7,
              decoration: BoxDecoration(
                color: MemoTheme.green,
                shape: BoxShape.circle,
              ),
            ),
            const SizedBox(width: 8),
            Flexible(
              child: Text(
                active.email,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 12.5, color: c.textSecondary),
              ),
            ),
            if (accounts.length > 1) ...[
              const SizedBox(width: 6),
              Text(
                '+${accounts.length - 1}',
                style: TextStyle(fontSize: 11, color: c.textDim),
              ),
            ],
            const SizedBox(width: 4),
            Icon(Icons.expand_more, size: 18, color: c.textDim),
          ],
        ),
      ),
    );
  }

  /// What Memo did with incoming mail, as one quiet line of counters.
  Widget _buildStatsLine(ThemeColors c, MailWatcherStats stats) {
    Widget item(IconData icon, String label, Color color, {String? tip}) {
      final row = Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(icon, size: 14, color: color),
          const SizedBox(width: 5),
          Text(label, style: TextStyle(fontSize: 12, color: c.textDim)),
        ],
      );
      return tip == null ? row : Tooltip(message: tip, child: row);
    }

    return Padding(
      padding: const EdgeInsets.only(top: 6),
      child: Wrap(
        spacing: 16,
        runSpacing: 4,
        children: [
          item(
            Icons.fact_check_outlined,
            L10n.t('mail_stats_evaluated', {'n': '${stats.totalEvaluated}'}),
            c.textDim,
          ),
          item(
            Icons.filter_alt_outlined,
            L10n.t('mail_stats_blocked', {'n': '${stats.droppedMarketing}'}),
            MemoTheme.warningOrange,
          ),
          item(
            Icons.psychology_outlined,
            L10n.t('mail_stats_indexed', {'n': '${stats.indexedInRag}'}),
            MemoTheme.green,
          ),
          item(
            Icons.event_available_outlined,
            L10n.t('mail_stats_calendar', {'n': '${stats.calendarExtracted}'}),
            MemoTheme.accent,
          ),
          if (stats.securityBlocked > 0)
            item(
              Icons.gpp_bad_outlined,
              L10n.t('mail_stats_security', {'n': '${stats.securityBlocked}'}),
              MemoTheme.red,
              tip: mailSecurityReason(stats.lastSecurityReason),
            ),
        ],
      ),
    );
  }

  Widget _buildSearchField(String accountId) {
    final c = MemoTheme.of(context);
    return TextField(
      controller: _searchController,
      style: TextStyle(fontSize: 13, color: c.textMain),
      textInputAction: TextInputAction.search,
      decoration: InputDecoration(
        isDense: true,
        hintText: L10n.t('mail_search_hint'),
        prefixIcon: const Icon(Icons.search, size: 18),
        suffixIcon: _isSearchActive
            ? IconButton(
                tooltip: L10n.t('mail_clear_search'),
                icon: const Icon(Icons.close, size: 18),
                onPressed: () {
                  _searchController.clear();
                  _loadInbox(accountId);
                },
              )
            : null,
      ),
      onSubmitted: (_) => _runSearch(accountId),
    );
  }

  Widget _buildConnectCardsRow(ThemeColors c) {
    return Row(
      children: [
        Expanded(
          child: _ProviderConnectCard(
            icon: Icons.mail_lock_outlined,
            title: L10n.t('mail_connect_gmail'),
            subtitle: L10n.t('mail_connect_gmail_desc'),
            accentColor: MemoTheme.red,
            onTap: () => _openOAuthConnectDialog('google'),
          ),
        ),
        const SizedBox(width: 12),
        Expanded(
          child: _ProviderConnectCard(
            icon: Icons.mark_email_read_outlined,
            title: L10n.t('mail_connect_outlook'),
            subtitle: L10n.t('mail_connect_outlook_desc'),
            accentColor: MemoTheme.accent,
            onTap: () => _openOAuthConnectDialog('microsoft'),
          ),
        ),
        const SizedBox(width: 12),
        Expanded(
          child: _ProviderConnectCard(
            icon: Icons.dns_outlined,
            title: L10n.t('mail_connect_custom'),
            subtitle: L10n.t('mail_connect_custom_desc'),
            accentColor: MemoTheme.green,
            onTap: _openCustomConnectDialog,
          ),
        ),
      ],
    );
  }

  Widget _buildEmptyAccountsState(ThemeColors c) {
    return Container(
      decoration: BoxDecoration(
        color: c.bgPanel,
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
        border: Border.all(color: c.borderSoft),
      ),
      alignment: Alignment.center,
      padding: const EdgeInsets.all(32),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(Icons.alternate_email, size: 48, color: c.textDim),
          const SizedBox(height: 12),
          Text(
            L10n.t('mail_no_accounts'),
            textAlign: TextAlign.center,
            style: TextStyle(fontSize: 14, color: c.textSecondary),
          ),
          const SizedBox(height: 20),
          LayoutBuilder(
            builder: (context, constraints) => constraints.maxWidth > 650
                ? _buildConnectCardsRow(c)
                : FilledButton(
                    onPressed: _addAccount,
                    child: Text(L10n.t('mail_add_account')),
                  ),
          ),
        ],
      ),
    );
  }

  Widget _buildWorkspace(ThemeColors c, String activeAccountId) {
    void reply(MailMessageDetail detail) => _openComposeDialog(
      accountId: activeAccountId,
      initialTo: detail.from,
      initialSubject: detail.subject.trim().toLowerCase().startsWith('re:')
          ? detail.subject.trim()
          : 'Re: ${detail.subject.trim()}',
      inReplyTo: detail.messageId,
    );
    final list = MailListPane(
      messages: _messages,
      selectedSeqNum: _selectedSeqNum,
      loading: _loadingInbox,
      error: _inboxError,
      onSelect: (seq) => _selectMessage(activeAccountId, seq),
      onRetry: () => _loadInbox(activeAccountId),
    );
    return LayoutBuilder(
      builder: (context, constraints) {
        final compact = constraints.maxWidth < 850;
        final reader = MailReaderPane(
          detail: _selectedDetail,
          loading: _loadingDetail,
          error: _detailError,
          onReply: () {
            if (_selectedDetail != null) reply(_selectedDetail!);
          },
          onAttachment: (attachment) async {
            final detail = _selectedDetail;
            if (detail != null) await _saveAttachment(activeAccountId, detail, attachment);
          },
          onBack: compact ? () => setState(_closeMessage) : null,
        );
        if (compact) return _selectedSeqNum == null ? list : reader;
        return Row(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            SizedBox(
              width: (constraints.maxWidth * .34).clamp(300.0, 400.0),
              child: list,
            ),
            const SizedBox(width: 12),
            Expanded(child: reader),
          ],
        );
      },
    );
  }
}

class _ProviderConnectCard extends StatelessWidget {
  final IconData icon;
  final String title;
  final String subtitle;
  final Color accentColor;
  final VoidCallback onTap;

  const _ProviderConnectCard({
    required this.icon,
    required this.title,
    required this.subtitle,
    required this.accentColor,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    return InkWell(
      onTap: onTap,
      borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
      child: Container(
        padding: const EdgeInsets.all(14),
        decoration: BoxDecoration(
          color: c.bgPanel,
          borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
          border: Border.all(color: c.borderSoft),
        ),
        child: Row(
          children: [
            Container(
              padding: const EdgeInsets.all(10),
              decoration: BoxDecoration(
                color: accentColor.withValues(alpha: 0.14),
                borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
              ),
              child: Icon(icon, size: 22, color: accentColor),
            ),
            const SizedBox(width: 12),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    title,
                    style: TextStyle(
                      fontSize: 14,
                      fontWeight: FontWeight.w700,
                      color: c.textMain,
                    ),
                  ),
                  const SizedBox(height: 2),
                  Text(
                    subtitle,
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 11, color: c.textDim),
                  ),
                ],
              ),
            ),
            Icon(Icons.chevron_right, size: 18, color: c.textDim),
          ],
        ),
      ),
    );
  }
}

class _MailComposeDialog extends ConsumerStatefulWidget {
  final String accountId;
  final String initialTo;
  final String initialSubject;
  final String inReplyTo;
  final void Function(String message, {bool isError}) onToast;

  const _MailComposeDialog({
    required this.accountId,
    required this.initialTo,
    required this.initialSubject,
    required this.inReplyTo,
    required this.onToast,
  });

  @override
  ConsumerState<_MailComposeDialog> createState() => _MailComposeDialogState();
}

class _MailComposeDialogState extends ConsumerState<_MailComposeDialog> {
  late final TextEditingController _toCtrl;
  final TextEditingController _ccCtrl = TextEditingController();
  late final TextEditingController _subjectCtrl;
  final TextEditingController _bodyCtrl = TextEditingController();
  bool _busy = false;

  /// The last attempt may have gone out although no confirmation came back.
  bool _uncertain = false;

  @override
  void initState() {
    super.initState();
    _toCtrl = TextEditingController(text: widget.initialTo);
    _subjectCtrl = TextEditingController(text: widget.initialSubject);
  }

  @override
  void dispose() {
    _toCtrl.dispose();
    _ccCtrl.dispose();
    _subjectCtrl.dispose();
    _bodyCtrl.dispose();
    super.dispose();
  }

  List<String> _splitAddresses(String raw) {
    final addresses = <String>[];
    var quoted = false;
    var escaped = false;
    var angleDepth = 0;
    var start = 0;
    for (var i = 0; i < raw.length; i++) {
      final char = raw[i];
      if (escaped) {
        escaped = false;
        continue;
      }
      if (quoted && char == r'\') {
        escaped = true;
        continue;
      }
      if (char == '"') {
        quoted = !quoted;
      }
      if (!quoted) {
        if (char == '<') angleDepth++;
        if (char == '>' && angleDepth > 0) angleDepth--;
        if (char == ',' && angleDepth == 0) {
          final address = raw.substring(start, i).trim();
          if (address.isNotEmpty) addresses.add(address);
          start = i + 1;
        }
      }
    }
    final last = raw.substring(start).trim();
    if (last.isNotEmpty) addresses.add(last);
    return addresses;
  }

  Future<void> _send() async {
    final to = _splitAddresses(_toCtrl.text);
    if (to.isEmpty || _busy) return;
    setState(() => _busy = true);
    try {
      await ref
          .read(apiClientProvider)
          .sendMail(
            accountId: widget.accountId,
            to: to,
            cc: _splitAddresses(_ccCtrl.text),
            subject: _subjectCtrl.text.trim(),
            body: _bodyCtrl.text,
            inReplyTo: widget.inReplyTo,
          );
      if (!mounted) return;
      widget.onToast(L10n.t('mail_sent_success'));
      Navigator.of(context).pop();
    } catch (e) {
      if (!mounted) return;
      final uncertain = _mayHaveBeenSent(e);
      setState(() {
        _busy = false;
        _uncertain = uncertain;
      });
      if (uncertain) return; // said in the window, where the next step is
      widget.onToast(
        L10n.t('mail_error_prefix', {'err': describeMailError(e)}),
        isError: true,
      );
    }
  }

  static bool _mayHaveBeenSent(Object e) {
    if (e is! DioException) return false;
    final data = e.response?.data;
    if (data is Map && data['error'] == 'mail_send_uncertain') return true;
    // No answer at all, after the request had left.
    return e.response == null &&
        (e.type == DioExceptionType.receiveTimeout || e.type == DioExceptionType.unknown);
  }

  Future<void> _saveDraft() async {
    final to = _splitAddresses(_toCtrl.text);
    if (_busy) return;
    setState(() => _busy = true);
    try {
      final folder = await ref
          .read(apiClientProvider)
          .saveMailDraft(
            accountId: widget.accountId,
            to: to,
            cc: _splitAddresses(_ccCtrl.text),
            subject: _subjectCtrl.text.trim(),
            body: _bodyCtrl.text,
            inReplyTo: widget.inReplyTo,
          );
      if (!mounted) return;
      widget.onToast(L10n.t('mail_draft_saved', {'folder': folder}));
      Navigator.of(context).pop();
    } catch (e) {
      if (!mounted) return;
      setState(() => _busy = false);
      widget.onToast(
        L10n.t('mail_error_prefix', {'err': describeMailError(e)}),
        isError: true,
      );
    }
  }

  // Not to be left while it sends: nobody would hear that the mail did not go
  // out, and the text would be gone.
  @override
  Widget build(BuildContext context) =>
      PopScope(canPop: !_busy, child: _dialog(context));

  Widget _dialog(BuildContext context) {
    return AlertDialog(
      title: Text(
        L10n.t(
          widget.initialTo.isNotEmpty
              ? 'mail_compose_reply_title'
              : 'mail_compose',
        ),
      ),
      content: SizedBox(
        width: 540,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              // On top: below the text a phone would not show it, only a
              // button that sends the mail a second time.
              if (_uncertain) ...[
                Text(
                  L10n.t('mail_send_uncertain'),
                  style: TextStyle(fontSize: 13, height: 1.4, color: MemoTheme.warningOrange),
                ),
                const SizedBox(height: 10),
              ],
              TextField(
                controller: _toCtrl,
                decoration: InputDecoration(
                  labelText: L10n.t('mail_to'),
                  isDense: true,
                ),
              ),
              const SizedBox(height: 10),
              TextField(
                controller: _ccCtrl,
                decoration: InputDecoration(
                  labelText: L10n.t('mail_cc'),
                  isDense: true,
                ),
              ),
              const SizedBox(height: 10),
              TextField(
                controller: _subjectCtrl,
                decoration: InputDecoration(
                  labelText: L10n.t('mail_subject'),
                  isDense: true,
                ),
              ),
              const SizedBox(height: 10),
              TextField(
                controller: _bodyCtrl,
                maxLines: 8,
                decoration: InputDecoration(hintText: L10n.t('mail_body_hint')),
              ),
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: _busy ? null : () => Navigator.of(context).pop(),
          child: Text(L10n.t('cancel')),
        ),
        OutlinedButton.icon(
          onPressed: _busy ? null : _saveDraft,
          icon: const Icon(Icons.drafts_outlined, size: 16),
          label: Text(L10n.t('mail_save_draft')),
        ),
        ElevatedButton.icon(
          onPressed: _busy ? null : _send,
          icon: const Icon(Icons.send, size: 16),
          label: Text(L10n.t(_uncertain ? 'mail_send_again' : 'mail_send')),
        ),
      ],
    );
  }
}
