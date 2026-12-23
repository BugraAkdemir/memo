import 'package:flutter/material.dart';
import 'dart:typed_data';
import 'package:url_launcher/url_launcher.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import '../../../core/theme.dart';
import '../../../core/api_client.dart';
import '../../../core/l10n.dart';
import 'dart:async';
import 'package:file_picker/file_picker.dart';
import '../../../providers/chat_provider.dart';
import '../../../core/friendly_error.dart';
import '../full_restart_dialog.dart';

class BackupRestoreTab extends ConsumerStatefulWidget {
  const BackupRestoreTab({super.key});

  @override
  ConsumerState<BackupRestoreTab> createState() => BackupRestoreTabState();
}

class BackupRestoreTabState extends ConsumerState<BackupRestoreTab> {
  // ── Yerel yedekleme durumu ──────────────────────────────────────
  bool _exporting = false;
  bool _importing = false;
  bool _includeModels = false;
  bool _wiping = false;
  bool _wipeConfirm1 = false;
  bool _wipeConfirm2 = false;

  // ── Bulut yedekleme durumu ──────────────────────────────────────
  bool _cloudConnected = false;
  String _cloudName = '';
  String _cloudEmail = '';
  String _cloudOp = ''; // 'connecting' | 'saving' | ''
  bool _showCredSetup = false;
  final _clientIdCtrl = TextEditingController();
  final _clientSecretCtrl = TextEditingController();
  final _passphraseCtrl = TextEditingController();
  Timer? _authPollTimer;

  // The Drive backup runs in the background on the backend; this is what it
  // last said about itself (GET /api/sync/status).
  Map<String, dynamic> _sync = const {};
  Timer? _syncTimer;

  // Copies Memo made by itself: daily, and before earlier restores.
  List<Map<String, dynamic>> _copies = const [];

  // How the daily copy is doing; null while unknown or on an older backend.
  Map<String, dynamic>? _autoBackup;

  // The app behind the settings. The settings can be closed during a restore;
  // the restart it ends in must be asked for all the same, because what is
  // changed before it is lost.
  late BuildContext _app;
  late MemoApiClient _api;

  // Only the page opened last follows a restore to its end.
  static int _lastPage = 0;
  final int _page = ++_lastPage;

  @override
  void initState() {
    super.initState();
    _loadCloudStatus();
    _loadCopies();
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    _app = Navigator.of(context, rootNavigator: true).context;
    _api = ref.read(apiClientProvider);
  }

  @override
  void dispose() {
    _authPollTimer?.cancel();
    _syncTimer?.cancel();
    if (_syncOp(_sync) == 'restore') unawaited(_followRestore());
    _clientIdCtrl.dispose();
    _clientSecretCtrl.dispose();
    _passphraseCtrl.dispose();
    super.dispose();
  }

  // ── Bulut metodları ─────────────────────────────────────────────

  Future<void> _loadCloudStatus() async {
    try {
      final api = ref.read(apiClientProvider);
      final connected = await api.checkSyncAuth();
      if (!mounted) return;
      if (connected) {
        final account = await api.getSyncAccount();
        final settings = await api.getSyncSettings();
        if (!mounted) return;
        setState(() {
          _cloudConnected = true;
          _cloudName = account['name'] as String? ?? '';
          _cloudEmail = account['email'] as String? ?? '';
          _clientIdCtrl.text = settings['client_id'] as String? ?? '';
          _clientSecretCtrl.text = settings['client_secret'] as String? ?? '';
          _passphraseCtrl.text = settings['passphrase'] as String? ?? '';
        });
        await _loadSyncStatus();
      } else {
        final settings = await api.getSyncSettings();
        if (!mounted) return;
        setState(() {
          _cloudConnected = false;
          _clientIdCtrl.text = settings['client_id'] as String? ?? '';
          _clientSecretCtrl.text = settings['client_secret'] as String? ?? '';
          _passphraseCtrl.text = settings['passphrase'] as String? ?? '';
        });
      }
    } catch (e) {
      debugPrint('backup_restore_tab: could not load cloud-backup settings: $e');
    }
  }

  /// If the passphrase field is empty, warns the user that their backup will
  /// be encrypted with a key derived from this device's machine ID and will
  /// not be restorable from any other device. Returns true if the user
  /// explicitly chooses to proceed anyway (or if a passphrase is set).
  Future<bool> _confirmEmptyPassphraseIfNeeded() async {
    if (_passphraseCtrl.text.trim().isNotEmpty) return true;
    final proceed = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(L10n.t('backup_passphrase_warning_title')),
        content: Text(L10n.t('backup_passphrase_warning_body')),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: Text(L10n.t('backup_set_passphrase_btn')),
          ),
          TextButton(
            onPressed: () => Navigator.pop(ctx, true),
            style: TextButton.styleFrom(foregroundColor: MemoTheme.warmBrown),
            child: Text(L10n.t('backup_device_specific_btn')),
          ),
        ],
      ),
    );
    return proceed == true;
  }

  Future<void> _saveCredentials() async {
    if (!await _confirmEmptyPassphraseIfNeeded()) return;
    setState(() { _cloudOp = 'saving'; });
    try {
      await ref.read(apiClientProvider).updateSyncSettings(
        enabled: true,
        clientId: _clientIdCtrl.text.trim(),
        clientSecret: _clientSecretCtrl.text.trim(),
        passphrase: _passphraseCtrl.text.trim(),
        tokenPath: '',
        intervalMessages: 50,
      );
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text(L10n.t('backup_creds_saved'))),
        );
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text(L10n.t('backup_save_error', {'e': FriendlyError.describeGeneric(e)}))),
        );
      }
    } finally {
      if (mounted) setState(() { _cloudOp = ''; });
    }
  }

  Future<void> _connectDrive() async {
    if (_clientIdCtrl.text.trim().isEmpty || _clientSecretCtrl.text.trim().isEmpty) {
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text(L10n.t('backup_enter_creds_first'))),
      );
      return;
    }
    if (!await _confirmEmptyPassphraseIfNeeded()) return;
    setState(() { _cloudOp = 'connecting'; });
    try {
      await ref.read(apiClientProvider).updateSyncSettings(
        enabled: true,
        clientId: _clientIdCtrl.text.trim(),
        clientSecret: _clientSecretCtrl.text.trim(),
        passphrase: _passphraseCtrl.text.trim(),
        tokenPath: '',
        intervalMessages: 50,
      );
      final api = ref.read(apiClientProvider);
      final url = await api.startSyncAuth();
      if (url.isNotEmpty) {
        await launchUrl(Uri.parse(url), mode: LaunchMode.externalApplication);
      }
      // Yetkilendirme tamamlanana kadar her 3 saniyede bir sorgula (max 2 dk)
      int attempts = 0;
      int consecutiveFailures = 0;
      const maxConsecutiveFailures = 4;
      _authPollTimer?.cancel();
      _authPollTimer = Timer.periodic(const Duration(seconds: 3), (t) async {
        attempts++;
        if (attempts > 40) {
          t.cancel();
          if (mounted) {
            setState(() { _cloudOp = ''; });
            ScaffoldMessenger.of(context).showSnackBar(
              SnackBar(content: Text(L10n.t('backup_auth_timeout'))),
            );
          }
          return;
        }
        try {
          final done = await ref.read(apiClientProvider).checkSyncAuth();
          consecutiveFailures = 0;
          if (done) {
            t.cancel();
            await _loadCloudStatus();
            if (mounted) setState(() { _cloudOp = ''; });
          }
        } catch (_) {
          consecutiveFailures++;
          if (consecutiveFailures >= maxConsecutiveFailures) {
            t.cancel();
            if (mounted) {
              setState(() { _cloudOp = ''; });
              ScaffoldMessenger.of(context).showSnackBar(
                SnackBar(
                  content: Text(L10n.t('backup_auth_check_failed')),
                ),
              );
            }
          }
        }
      });
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text(L10n.t('backup_connection_error', {'e': FriendlyError.describeGeneric(e)}))),
        );
        setState(() { _cloudOp = ''; });
      }
    }
  }

  /// Reads the state of the Drive backup and keeps reading while something
  /// runs. The operation itself reports nothing: before this, a full Drive or
  /// an expired login was never told to anyone.
  Future<void> _loadSyncStatus() async {
    final before = _sync;
    Map<String, dynamic> now;
    try {
      now = await ref.read(apiClientProvider).getSyncStatus();
    } catch (e) {
      debugPrint('backup_restore_tab: could not read the sync status: $e');
      now = before;
    }
    if (!mounted) return;
    setState(() => _sync = now);
    final running = _syncOp(now).isNotEmpty;
    _syncTimer?.cancel();
    if (running) {
      _syncTimer = Timer(const Duration(seconds: 2), _loadSyncStatus);
      return;
    }
    if (_syncOp(before) == 'restore') {
      // A restore this page was watching just ended.
      await _restoreEnded(before, now);
    } else if ('${now['restored_at'] ?? ''}'.isNotEmpty) {
      // Memo only knows this until it restarts, so that is still to come.
      await _showRestoredDialog();
    }
  }

  Future<void> _restoreEnded(
    Map<String, dynamic> before,
    Map<String, dynamic> now,
  ) async {
    if (now['restored_at'] != before['restored_at']) {
      await _showRestoredDialog();
    } else if (now['last_error_code'] == 'safety_copy_failed') {
      if (await _confirmNoCopy(_syncError(now))) await _startPull(withoutCopy: true);
    } else if (!mounted && _app.mounted && _syncError(now).isNotEmpty) {
      // The open page shows this by itself.
      ScaffoldMessenger.of(_app).showSnackBar(
        SnackBar(
          content: Text(L10n.t('backup_restore_error', {'e': _syncError(now)})),
        ),
      );
    }
  }

  /// Waits for a restore from Drive after the settings were closed.
  Future<void> _followRestore() async {
    await null; // the whole app may be closing
    final before = _sync;
    while (_page == _lastPage && _app.mounted) {
      await Future<void>.delayed(const Duration(seconds: 2));
      Map<String, dynamic> now;
      try {
        now = await _api.getSyncStatus();
      } catch (e) {
        debugPrint('backup_restore_tab: could not read the sync status: $e');
        continue;
      }
      if (_syncOp(now).isNotEmpty) continue;
      if (_page == _lastPage) await _restoreEnded(before, now);
      return;
    }
  }

  String _syncOp(Map<String, dynamic> status) => status['op'] as String? ?? '';

  String _syncError(Map<String, dynamic> status) =>
      FriendlyError.describeCode(status['last_error_code'] as String?) ??
      (status['last_error'] as String? ?? '');

  Future<void> _backupNow() async {
    try {
      await ref.read(apiClientProvider).triggerSync();
      await _loadSyncStatus();
    } catch (e) {
      _snack('backup_error', e);
    }
  }

  Future<void> _restoreCloud() async {
    if (!await _confirmRestore(L10n.t('backup_restore_cloud_title'))) return;
    await _startPull();
  }

  Future<void> _startPull({bool withoutCopy = false}) async {
    try {
      await _api.pullSync(withoutCopy: withoutCopy);
      // Watched from here on, so its end is noticed even when it is quick.
      _sync = {..._sync, 'op': 'restore'};
      if (!mounted) return await _followRestore();
      setState(() {});
      await _loadSyncStatus();
    } catch (e) {
      _snack('backup_restore_error', e);
    }
  }

  void _snack(String key, Object error) {
    if (!_app.mounted) return;
    ScaffoldMessenger.of(_app).showSnackBar(
      SnackBar(
        content: Text(
          L10n.t(key, {'e': FriendlyError.describeGeneric(error)}),
        ),
      ),
    );
  }

  Future<void> _disconnectCloud() async {
    final confirm = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(L10n.t('backup_disconnect_drive_title')),
        content: Text(L10n.t('backup_disconnect_drive_body')),
        actions: [
          TextButton(onPressed: () => Navigator.pop(ctx, false), child: Text(L10n.t('cancel'))),
          TextButton(
            onPressed: () => Navigator.pop(ctx, true),
            style: TextButton.styleFrom(foregroundColor: MemoTheme.red),
            child: Text(L10n.t('backup_disconnect_btn')),
          ),
        ],
      ),
    );
    if (confirm != true) return;
    try {
      await ref.read(apiClientProvider).disconnectSync();
      if (mounted) {
        setState(() {
          _cloudConnected = false;
          _cloudName = '';
          _cloudEmail = '';
        });
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text(L10n.t('backup_disconnected'))),
        );
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text(L10n.t('backup_error_generic', {'e': FriendlyError.describeGeneric(e)}))),
        );
      }
    }
  }

  // ── Geri yükleme: sor, kopyala, yeniden başlat ──────────────────

  Future<void> _loadCopies() async {
    try {
      final answer = await ref.read(apiClientProvider).getBackupCopies();
      if (!mounted) return;
      setState(() {
        _copies = answer.copies;
        _autoBackup = answer.auto;
      });
    } catch (e) {
      debugPrint('backup_restore_tab: could not list the copies: $e');
    }
  }

  Future<void> _setAutoBackup(bool enabled) async {
    try {
      final answer = await ref.read(apiClientProvider).setAutoBackup(enabled);
      if (!mounted) return;
      setState(() {
        _copies = answer.copies;
        _autoBackup = answer.auto;
      });
    } catch (e) {
      _snack('backup_save_error', e);
    }
  }

  /// Says exactly what a restore replaces and asks. [detail] names the source.
  Future<bool> _confirmRestore(String title, {String? detail}) async {
    if (!mounted) return false;
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(title),
        content: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              if (detail != null) ...[
                Text(
                  detail,
                  style: const TextStyle(fontWeight: FontWeight.w600),
                ),
                const SizedBox(height: 10),
              ],
              Text(L10n.t('backup_restore_confirm_what')),
              const SizedBox(height: 10),
              Text(L10n.t('backup_restore_confirm_copy')),
            ],
          ),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: Text(L10n.t('cancel')),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(ctx, true),
            child: Text(L10n.t('backup_restore_confirm_btn')),
          ),
        ],
      ),
    );
    return ok == true;
  }

  /// The backend changed nothing because it could not copy the current data.
  /// Going on without a copy is the person's decision.
  Future<bool> _confirmNoCopy(String reason) async {
    if (!_app.mounted) return false;
    final ok = await showDialog<bool>(
      context: _app,
      builder: (ctx) => AlertDialog(
        title: Text(L10n.t('backup_no_copy_title')),
        content: SingleChildScrollView(
          child: Text(L10n.t('backup_no_copy_body', {'reason': reason})),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, true),
            child: Text(
              L10n.t('backup_no_copy_continue'),
              style: TextStyle(color: MemoTheme.red),
            ),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: Text(L10n.t('cancel')),
          ),
        ],
      ),
    );
    return ok == true;
  }

  /// Runs a restore that answers when it is done, and ends in the restart.
  Future<void> _restore(
    Future<void> Function({bool withoutCopy}) run, {
    required String errorKey,
  }) async {
    if (!mounted) return;
    setState(() => _importing = true);
    try {
      try {
        await run();
      } catch (e) {
        if (FriendlyError.codeOf(e) != 'safety_copy_failed') rethrow;
        if (!await _confirmNoCopy(FriendlyError.describeGeneric(e))) return;
        await run(withoutCopy: true);
      }
      await _showRestoredDialog();
    } catch (e) {
      _snack(errorKey, e);
    } finally {
      if (mounted) setState(() => _importing = false);
    }
  }

  Future<void> _showRestoredDialog() =>
      _askRestart(L10n.t('backup_restored_title'), L10n.t('backup_restored_body'));

  Future<void> _askRestart(String title, String body) async {
    if (!_app.mounted) return;
    await showFullRestartDialog(_app, title: title, body: body);
  }

  Future<void> _restoreCopy(Map<String, dynamic> copy) async {
    final name = copy['name'] as String? ?? '';
    final detail = L10n.t('backup_restore_confirm_file', {
      'name': _when(copy['created_at']),
      'size': _size(copy['size']),
    });
    if (!await _confirmRestore(
      L10n.t('backup_restore_confirm_title'),
      detail: detail,
    )) {
      return;
    }
    if (!mounted) return;
    final api = ref.read(apiClientProvider);
    await _restore(
      ({bool withoutCopy = false}) =>
          api.restoreBackupCopy(name, withoutCopy: withoutCopy),
      errorKey: 'backup_restore_error',
    );
  }

  /// A backend timestamp in this device's time zone, as 2026-12-23 14:05.
  String _when(Object? value) {
    final t = value is String ? DateTime.tryParse(value)?.toLocal() : null;
    if (t == null) return '?';
    String two(int n) => n.toString().padLeft(2, '0');
    return '${t.year}-${two(t.month)}-${two(t.day)} ${two(t.hour)}:${two(t.minute)}';
  }

  String _size(Object? bytes) {
    final b = bytes is num ? bytes.toDouble() : 0.0;
    if (b < 1024 * 1024) return '${(b / 1024).ceil()} KB';
    return '${(b / (1024 * 1024)).toStringAsFixed(1)} MB';
  }

  // ── Yerel yedekleme metodları ───────────────────────────────────

  Future<String?> _backupPassword({required bool exporting}) async {
    final controller = TextEditingController();
    final result = await showDialog<String>(
      context: context,
      builder: (context) => StatefulBuilder(
        builder: (context, setDialogState) => AlertDialog(
          title: Text(L10n.t('backup_password_title')),
          content: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(
                L10n.t(
                  exporting
                      ? 'backup_password_export_help'
                      : 'backup_password_import_help',
                ),
              ),
              TextField(
                controller: controller,
                obscureText: true,
                autofocus: true,
                decoration: InputDecoration(
                  labelText: L10n.t('backup_password_label'),
                ),
                onChanged: (_) => setDialogState(() {}),
              ),
            ],
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(context),
              child: Text(L10n.t('cancel')),
            ),
            TextButton(
              onPressed: controller.text.runes.length >= (exporting ? 8 : 1)
                  ? () => Navigator.pop(context, controller.text)
                  : null,
              child: Text(L10n.t('confirm')),
            ),
          ],
        ),
      ),
    );
    // The dialog route may still animate after its future resolves.
    WidgetsBinding.instance.addPostFrameCallback((_) {
      controller.dispose();
    });
    return result;
  }

  Future<void> _export() async {
    if (_exporting) return;
    setState(() => _exporting = true);
    try {
      final password = await _backupPassword(exporting: true);
      if (password == null || !mounted) return;
      final api = ref.read(apiClientProvider);
      final data = await api.exportData(
        includeModels: _includeModels,
        password: password,
      );
      if (!mounted) return;

      // saveFile writes the bytes itself now and returns where they landed
      // instead of a path to write to — which is also what makes this work
      // on Android/iOS, where the old path-returning shape was simply
      // unimplemented. The Uri is not necessarily a file:// path there
      // (content:// on Android), so don't assume one for the message.
      final saved = await FilePicker.saveFile(
        dialogTitle: L10n.t('backup_export_dialog_title'),
        fileName: 'memo_backup.memo',
        bytes: Uint8List.fromList(data),
        type: FileType.any,
      );
      if (saved != null) {
        if (mounted) {
          final where = saved.scheme == 'file'
              ? saved.toFilePath()
              : saved.toString();
          ScaffoldMessenger.of(context).showSnackBar(
            SnackBar(
              content: Text(L10n.t('backup_export_saved', {'path': where})),
            ),
          );
        }
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text(
              L10n.t('backup_export_error', {
                'e': FriendlyError.describeGeneric(e),
              }),
            ),
          ),
        );
      }
    } finally {
      if (mounted) setState(() => _exporting = false);
    }
  }

  Future<void> _import() async {
    if (_importing) return;
    try {
      // pickFile (singular) replaces pickFiles + taking .files.first:
      // pickFiles now defaults to allowMultiple and returns a plain List.
      // readAsBytes() also replaces the old withData/bytes-vs-path dance —
      // it loads from wherever the file actually lives, which on web is a
      // blob with no path at all and on Android may be a content:// URI.
      final picked = await FilePicker.pickFile(
        dialogTitle: L10n.t('backup_import_dialog_title'),
        type: FileType.any,
      );
      if (picked == null) return;

      final data = await picked.readAsBytes();
      if (data.isEmpty) return;
      const magic = [77, 69, 77, 79, 66, 65, 67, 75, 85, 80, 49, 0];
      final encrypted =
          data.length >= magic.length &&
          List.generate(
            magic.length,
            (i) => data[i] == magic[i],
          ).every((v) => v);
      if (!await _confirmRestore(
        L10n.t('backup_restore_confirm_title'),
        detail: L10n.t('backup_restore_confirm_file', {
          'name': picked.name,
          'size': _size(data.length),
        }),
      )) {
        return;
      }
      String? password;
      if (encrypted) {
        if (!mounted) return;
        password = await _backupPassword(exporting: false);
        if (password == null) return;
      }
      if (!mounted) return;
      final api = ref.read(apiClientProvider);
      await _restore(
        ({bool withoutCopy = false}) =>
            api.importData(data, password: password, withoutCopy: withoutCopy),
        errorKey: 'backup_import_error',
      );
    } catch (e) {
      _snack('backup_import_error', e);
    }
  }

  Future<void> _wipe() async {
    if (_wiping) return;
    setState(() => _wiping = true);
    try {
      await _api.wipeData();
      await _askRestart(L10n.t('backup_restart_title'), L10n.t('backup_wiped_body'));
    } catch (e) {
      _snack('backup_wipe_error', e);
    } finally {
      if (mounted) {
        setState(() {
          _wiping = false;
          _wipeConfirm1 = false;
          _wipeConfirm2 = false;
        });
      }
    }
  }

  Widget _copiesSection() {
    final theme = MemoTheme.of(context);
    final auto = _autoBackup;
    final problemKey = switch (auto?['problem']) {
      'disk_full' => 'backup_auto_problem_disk',
      'too_large' => 'backup_auto_problem_large',
      'failed' => 'backup_auto_problem_failed',
      _ => null,
    };
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        const SizedBox(height: 28),
        Text(
          L10n.t('backup_copies_title'),
          style: TextStyle(
            fontWeight: FontWeight.bold,
            fontSize: 16,
            color: theme.textMain,
          ),
        ),
        const SizedBox(height: 8),
        Text(
          L10n.t('backup_copies_desc'),
          style: TextStyle(color: theme.textDim, fontSize: 13),
        ),
        const SizedBox(height: 12),
        if (auto != null)
          Card(
            child: SwitchListTile(
              title: Text(L10n.t('backup_auto_title')),
              subtitle: Text(
                L10n.t(problemKey ?? 'backup_auto_desc'),
                style: TextStyle(
                  fontSize: 12,
                  color: problemKey == null ? theme.textDim : MemoTheme.red,
                ),
              ),
              value: auto['enabled'] == true,
              onChanged: _setAutoBackup,
              activeThumbColor: MemoTheme.accent,
            ),
          ),
        for (final copy in _copies)
          Card(
            child: ListTile(
              leading: Icon(Icons.history_rounded, color: theme.textDim),
              title: Text(
                L10n.t('backup_copy_item', {'when': _when(copy['created_at'])}),
              ),
              subtitle: Text(
                '${L10n.t(copy['kind'] == 'automatic' ? 'backup_copy_kind_auto' : 'backup_copy_kind_restore')} · ${_size(copy['size'])}',
                style: TextStyle(fontSize: 12, color: theme.textDim),
              ),
              trailing: TextButton(
                onPressed: _importing ? null : () => _restoreCopy(copy),
                child: Text(L10n.t('backup_copy_restore')),
              ),
            ),
          ),
      ],
    );
  }

  /// When the last backup worked, what runs now, and what failed.
  Widget _syncStatusLine() {
    final theme = MemoTheme.of(context);
    final op = _syncOp(_sync);
    final failedOp = _sync['last_error_op'] as String? ?? '';
    final last = _sync['last_backup_at'];
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        if (op.isNotEmpty)
          Row(
            children: [
              const SizedBox(
                width: 14,
                height: 14,
                child: CircularProgressIndicator(strokeWidth: 2),
              ),
              const SizedBox(width: 10),
              Expanded(
                child: Text(
                  L10n.t(
                    op == 'restore'
                        ? 'backup_sync_running_restore'
                        : 'backup_sync_running_backup',
                  ),
                  style: TextStyle(fontSize: 13, color: theme.textMain),
                ),
              ),
            ],
          )
        else
          Text(
            last == null
                ? L10n.t('backup_sync_never')
                : L10n.t('backup_sync_last', {
                    'when': _when(last),
                    'size': _size(_sync['last_backup_size']),
                  }),
            style: TextStyle(fontSize: 13, color: theme.textMain),
          ),
        if (op.isEmpty && failedOp.isNotEmpty) ...[
          const SizedBox(height: 8),
          Text(
            L10n.t(
              failedOp == 'restore'
                  ? 'backup_sync_failed_restore'
                  : 'backup_sync_failed_backup',
              {
                'when': _when(_sync['last_error_at']),
                'reason': _syncError(_sync),
              },
            ),
            style: TextStyle(fontSize: 13, color: MemoTheme.red),
          ),
          Align(
            alignment: Alignment.centerLeft,
            child: TextButton.icon(
              onPressed: failedOp == 'restore' ? _restoreCloud : _backupNow,
              icon: const Icon(Icons.refresh_rounded, size: 16),
              label: Text(L10n.t('retry')),
            ),
          ),
        ],
      ],
    );
  }

  @override
  Widget build(BuildContext context) {
    return ListView(
      padding: EdgeInsets.all(32),
      children: [
        Text(
          L10n.t('backup_section_title'),
          style: Theme.of(context).textTheme.titleLarge?.copyWith(
            fontWeight: FontWeight.bold,
            color: MemoTheme.of(context).textMain,
          ),
        ),
        SizedBox(height: 12),
        Text(
          L10n.t('backup_section_desc'),
          style: TextStyle(color: MemoTheme.of(context).textDim, fontSize: 13),
        ),
        SizedBox(height: 24),

        // Include models toggle
        Card(
          child: SwitchListTile(
            title: Text(L10n.t('backup_include_models')),
            subtitle: Text(
              L10n.t('backup_include_models_sub'),
              style: TextStyle(
                fontSize: 12,
                color: MemoTheme.of(context).textDim,
              ),
            ),
            value: _includeModels,
            onChanged: (v) => setState(() => _includeModels = v),
            secondary: Icon(Icons.model_training, color: MemoTheme.accent),
          ),
        ),
        SizedBox(height: 12),

        // Export
        Card(
          child: ListTile(
            leading: Icon(Icons.file_upload_outlined, color: MemoTheme.accent),
            title: Text(L10n.t('backup_export_btn')),
            subtitle: Text(
              L10n.t('backup_export_desc'),
              style: TextStyle(
                fontSize: 12,
                color: MemoTheme.of(context).textDim,
              ),
            ),
            trailing: _exporting
                ? SizedBox(
                    width: 20,
                    height: 20,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  )
                : Icon(Icons.download, color: MemoTheme.of(context).textDim),
            onTap: _exporting ? null : _export,
          ),
        ),
        SizedBox(height: 12),

        // Import
        Card(
          child: ListTile(
            leading: Icon(
              Icons.file_download_outlined,
              color: MemoTheme.warmBrown,
            ),
            title: Text(L10n.t('backup_import_btn')),
            subtitle: Text(
              L10n.t('backup_import_desc'),
              style: TextStyle(
                fontSize: 12,
                color: MemoTheme.of(context).textDim,
              ),
            ),
            trailing: _importing
                ? SizedBox(
                    width: 20,
                    height: 20,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  )
                : Icon(Icons.upload, color: MemoTheme.of(context).textDim),
            onTap: _importing ? null : _import,
          ),
        ),
        if (_copies.isNotEmpty || _autoBackup != null) _copiesSection(),
        SizedBox(height: 32),

        // Wipe All Data
        Text(
          L10n.t('backup_wipe_title'),
          style: TextStyle(
            fontWeight: FontWeight.bold,
            fontSize: 16,
            color: MemoTheme.warmBrown,
          ),
        ),
        SizedBox(height: 8),
        for (final key in const [
          'backup_wipe_desc',
          'backup_wipe_keeps',
          'backup_wipe_closes_remote',
        ])
          Padding(
            padding: const EdgeInsets.only(bottom: 6),
            child: Text(
              L10n.t(key),
              style: TextStyle(
                color: MemoTheme.of(context).textDim,
                fontSize: 13,
              ),
            ),
          ),
        SizedBox(height: 12),
        if (!_wipeConfirm1)
          Card(
            child: ListTile(
              leading: Icon(Icons.delete_forever, color: MemoTheme.warmBrown),
              title: Text(
                L10n.t('backup_wipe_btn'),
                style: TextStyle(color: MemoTheme.warmBrown),
              ),
              subtitle: Text(
                L10n.t('backup_wipe_irreversible'),
                style: TextStyle(
                  fontSize: 12,
                  color: MemoTheme.of(context).textDim,
                ),
              ),
              trailing: Icon(Icons.warning_amber, color: MemoTheme.warmBrown),
              onTap: () => setState(() => _wipeConfirm1 = true),
            ),
          ),
        if (_wipeConfirm1 && !_wipeConfirm2)
          Card(
            color: MemoTheme.warmBrown.withValues(alpha: 0.08),
            child: ListTile(
              leading: Icon(Icons.delete_forever, color: Colors.redAccent),
              title: Text(
                L10n.t('backup_wipe_confirm_title'),
                style: TextStyle(color: Colors.redAccent),
              ),
              subtitle: Text(
                L10n.t('backup_wipe_confirm_body'),
                style: TextStyle(
                  fontSize: 12,
                  color: MemoTheme.of(context).textDim,
                ),
              ),
              trailing: Row(
                mainAxisSize: MainAxisSize.min,
                children: [
                  IconButton(
                    icon: Icon(
                      Icons.close,
                      color: MemoTheme.of(context).textDim,
                    ),
                    onPressed: () => setState(() {
                      _wipeConfirm1 = false;
                      _wipeConfirm2 = false;
                    }),
                  ),
                  Icon(Icons.warning, color: Colors.redAccent),
                ],
              ),
              onTap: () => setState(() => _wipeConfirm2 = true),
            ),
          ),
        if (_wipeConfirm2)
          Card(
            color: MemoTheme.red.withValues(alpha: 0.12),
            child: ListTile(
              leading: _wiping
                  ? SizedBox(
                      width: 20,
                      height: 20,
                      child: CircularProgressIndicator(strokeWidth: 2),
                    )
                  : Icon(Icons.delete_sweep, color: MemoTheme.red),
              title: Text(
                L10n.t('delete'),
                style: TextStyle(
                  color: MemoTheme.red,
                  fontWeight: FontWeight.bold,
                ),
              ),
              subtitle: Text(
                L10n.t('backup_wipe_final_confirm'),
                style: TextStyle(
                  fontSize: 12,
                  color: MemoTheme.of(context).textDim,
                ),
              ),
              trailing: IconButton(
                icon: Icon(Icons.close, color: MemoTheme.of(context).textDim),
                onPressed: () => setState(() {
                  _wipeConfirm1 = false;
                  _wipeConfirm2 = false;
                }),
              ),
              onTap: _wiping ? null : _wipe,
            ),
          ),

        // ── Bulut Yedekleme ────────────────────────────────────────
        SizedBox(height: 40),
        Divider(color: MemoTheme.of(context).borderSoft),
        SizedBox(height: 24),

        Row(
          children: [
            Icon(Icons.cloud_outlined, color: MemoTheme.accent, size: 22),
            SizedBox(width: 10),
            Text(
              L10n.t('backup_cloud_title'),
              style: TextStyle(
                fontWeight: FontWeight.bold,
                fontSize: 16,
                color: MemoTheme.of(context).textMain,
              ),
            ),
          ],
        ),
        SizedBox(height: 8),
        Text(
          L10n.t('backup_cloud_desc'),
          style: TextStyle(color: MemoTheme.of(context).textDim, fontSize: 13),
        ),
        SizedBox(height: 20),

        // Bağlantı durumu kartı
        Container(
          padding: EdgeInsets.all(16),
          decoration: BoxDecoration(
            color: _cloudConnected
                ? MemoTheme.green.withValues(alpha: 0.08)
                : MemoTheme.of(context).bgPanel,
            borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
            border: Border.all(
              color: _cloudConnected
                  ? MemoTheme.green.withValues(alpha: 0.3)
                  : MemoTheme.of(context).borderSoft,
            ),
          ),
          child: Row(
            children: [
              Container(
                width: 44,
                height: 44,
                decoration: BoxDecoration(
                  color: _cloudConnected
                      ? MemoTheme.green.withValues(alpha: 0.15)
                      : MemoTheme.of(context).bgElement,
                  shape: BoxShape.circle,
                ),
                child: Icon(
                  _cloudConnected ? Icons.cloud_done : Icons.cloud_off,
                  color: _cloudConnected
                      ? MemoTheme.green
                      : MemoTheme.of(context).textDim,
                  size: 22,
                ),
              ),
              SizedBox(width: 14),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      _cloudConnected ? L10n.t('backup_drive_connected') : L10n.t('backup_drive_not_connected'),
                      style: TextStyle(
                        fontWeight: FontWeight.w600,
                        fontSize: 14,
                        color: _cloudConnected
                            ? MemoTheme.green
                            : MemoTheme.of(context).textMain,
                      ),
                    ),
                    if (_cloudConnected && _cloudEmail.isNotEmpty)
                      Padding(
                        padding: EdgeInsets.only(top: 2),
                        child: Text(
                          '$_cloudName • $_cloudEmail',
                          style: TextStyle(
                            fontSize: 12,
                            color: MemoTheme.of(context).textDim,
                          ),
                        ),
                      ),
                    if (!_cloudConnected)
                      Padding(
                        padding: EdgeInsets.only(top: 2),
                        child: Text(
                          L10n.t('backup_enter_creds_to_connect'),
                          style: TextStyle(
                            fontSize: 12,
                            color: MemoTheme.of(context).textDim,
                          ),
                        ),
                      ),
                    if (_cloudOp == 'connecting')
                      Padding(
                        padding: EdgeInsets.only(top: 4),
                        child: Row(
                          children: [
                            SizedBox(
                              width: 12,
                              height: 12,
                              child: CircularProgressIndicator(strokeWidth: 2),
                            ),
                            SizedBox(width: 6),
                            Text(
                              L10n.t('backup_auth_waiting'),
                              style: TextStyle(
                                fontSize: 11,
                                color: MemoTheme.accent,
                              ),
                            ),
                          ],
                        ),
                      ),
                  ],
                ),
              ),
              if (_cloudConnected)
                TextButton(
                  onPressed: _cloudOp.isNotEmpty ? null : _disconnectCloud,
                  style: TextButton.styleFrom(foregroundColor: MemoTheme.red),
                  child: Text(L10n.t('backup_disconnect_short'), style: TextStyle(fontSize: 12)),
                ),
            ],
          ),
        ),

        // Kimlik bilgileri formu (bağlı değilse veya ayarlar açıksa)
        if (!_cloudConnected || _showCredSetup) ...[
          SizedBox(height: 16),
          Row(
            children: [
              Expanded(
                child: Text(
                  L10n.t('backup_oauth_creds_title'),
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontWeight: FontWeight.w600,
                    fontSize: 13,
                    color: MemoTheme.of(context).textMain,
                  ),
                ),
              ),
              if (_cloudConnected)
                TextButton(
                  onPressed: () => setState(() => _showCredSetup = false),
                  child: Text(L10n.t('close'), style: TextStyle(fontSize: 12)),
                ),
            ],
          ),
          SizedBox(height: 4),
          Text(
            L10n.t('backup_oauth_creds_hint'),
            style: TextStyle(fontSize: 12, color: MemoTheme.of(context).textDim),
          ),
          SizedBox(height: 12),
          CloudTextField(
            label: 'Client ID',
            controller: _clientIdCtrl,
            hint: 'xxxx.apps.googleusercontent.com',
          ),
          SizedBox(height: 8),
          CloudTextField(
            label: 'Client Secret',
            controller: _clientSecretCtrl,
            hint: 'GOCSPX-...',
            obscure: true,
          ),
          SizedBox(height: 8),
          CloudTextField(
            label: L10n.t('backup_encryption_passphrase'),
            controller: _passphraseCtrl,
            hint: L10n.t('backup_passphrase_hint'),
            obscure: true,
          ),
          SizedBox(height: 12),
          Row(
            mainAxisAlignment: MainAxisAlignment.end,
            children: [
              if (!_cloudConnected) ...[
                OutlinedButton(
                  onPressed: _cloudOp.isNotEmpty ? null : _saveCredentials,
                  child: _cloudOp == 'saving'
                      ? SizedBox(
                          width: 14,
                          height: 14,
                          child: CircularProgressIndicator(strokeWidth: 2),
                        )
                      : Text(L10n.t('save')),
                ),
                SizedBox(width: 8),
                FilledButton.icon(
                  onPressed: _cloudOp.isNotEmpty ? null : _connectDrive,
                  icon: _cloudOp == 'connecting'
                      ? SizedBox(
                          width: 14,
                          height: 14,
                          child: CircularProgressIndicator(
                            strokeWidth: 2,
                            color: MemoTheme.of(context).textInverse,
                          ),
                        )
                      : Icon(Icons.login, size: 16),
                  label: Text(L10n.t('backup_connect_drive_btn')),
                  style: FilledButton.styleFrom(backgroundColor: MemoTheme.accent),
                ),
              ] else ...[
                FilledButton(
                  onPressed: _cloudOp.isNotEmpty ? null : _saveCredentials,
                  style: FilledButton.styleFrom(backgroundColor: MemoTheme.accent),
                  child: _cloudOp == 'saving'
                      ? SizedBox(
                          width: 14,
                          height: 14,
                          child: CircularProgressIndicator(
                            strokeWidth: 2,
                            color: MemoTheme.of(context).textInverse,
                          ),
                        )
                      : Text(L10n.t('backup_update_creds_btn')),
                ),
              ],
            ],
          ),
        ],

        // Bağlı iken yedekleme eylemleri
        if (_cloudConnected) ...[
          SizedBox(height: 16),
          Row(
            children: [
              Expanded(
                child: Text(
                  L10n.t('backup_operations_title'),
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontWeight: FontWeight.w600,
                    fontSize: 13,
                    color: MemoTheme.of(context).textMain,
                  ),
                ),
              ),
              TextButton(
                onPressed: () => setState(() => _showCredSetup = !_showCredSetup),
                child: Text(
                  _showCredSetup ? L10n.t('backup_close_settings') : L10n.t('backup_edit_creds'),
                  style: TextStyle(fontSize: 12),
                ),
              ),
            ],
          ),
          SizedBox(height: 8),

          _syncStatusLine(),
          SizedBox(height: 8),

          Card(
            child: ListTile(
              leading: Icon(
                Icons.cloud_upload_outlined,
                color: MemoTheme.accent,
              ),
              title: Text(
                L10n.t('backup_backup_now'),
                style: TextStyle(fontSize: 14),
              ),
              subtitle: Text(
                L10n.t('backup_backup_now_desc'),
                style: TextStyle(
                  fontSize: 11,
                  color: MemoTheme.of(context).textDim,
                ),
              ),
              onTap: _cloudOp.isNotEmpty || _syncOp(_sync).isNotEmpty
                  ? null
                  : _backupNow,
            ),
          ),
          Card(
            child: ListTile(
              leading: Icon(
                Icons.cloud_download_outlined,
                color: MemoTheme.warmBrown,
              ),
              title: Text(
                L10n.t('backup_restore_btn_short'),
                style: TextStyle(fontSize: 14),
              ),
              subtitle: Text(
                L10n.t('backup_restore_desc'),
                style: TextStyle(
                  fontSize: 11,
                  color: MemoTheme.of(context).textDim,
                ),
              ),
              onTap: _cloudOp.isNotEmpty || _syncOp(_sync).isNotEmpty
                  ? null
                  : _restoreCloud,
            ),
          ),
        ],
        SizedBox(height: 24),
      ],
    );
  }
}

class CloudTextField extends StatelessWidget {
  final String label;
  final TextEditingController controller;
  final String hint;
  final bool obscure;

  const CloudTextField({super.key,
    required this.label,
    required this.controller,
    required this.hint,
    this.obscure = false,
  });

  @override
  Widget build(BuildContext context) {
    return Row(
      children: [
        SizedBox(
          width: 160,
          child: Text(
            label,
            style: TextStyle(fontSize: 13, color: MemoTheme.of(context).textMain),
          ),
        ),
        Expanded(
          child: SizedBox(
            height: 36,
            child: TextField(
              controller: controller,
              obscureText: obscure,
              style: TextStyle(fontSize: 13),
              decoration: InputDecoration(
                hintText: hint,
                hintStyle: TextStyle(fontSize: 12),
                contentPadding: EdgeInsets.symmetric(horizontal: 12),
                filled: true,
                fillColor: MemoTheme.of(context).bgApp,
                border: OutlineInputBorder(
                  borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
                  borderSide: BorderSide(color: MemoTheme.of(context).borderSoft),
                ),
                enabledBorder: OutlineInputBorder(
                  borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
                  borderSide: BorderSide(color: MemoTheme.of(context).borderSoft),
                ),
                focusedBorder: OutlineInputBorder(
                  borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
                  borderSide: BorderSide(color: MemoTheme.accent),
                ),
              ),
            ),
          ),
        ),
      ],
    );
  }
}
