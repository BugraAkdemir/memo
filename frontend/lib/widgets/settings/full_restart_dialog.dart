import 'package:flutter/foundation.dart' show kIsWeb;
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/app_restart.dart';
import '../../core/backend_url.dart';
import '../../core/l10n.dart';
import '../../core/platform_capabilities.dart';
import '../../core/theme.dart';
import '../../providers/chat_provider.dart';
import '../../providers/settings_provider.dart';

/// Whether this app can restart the whole of Memo: only the desktop app that
/// talks to the backend on its own computer. A browser page or an app
/// connected to another computer could stop that Memo, but nothing would start
/// it again.
bool canRestartBackend({required bool isWeb, required String backendUrl}) =>
    !isWeb && localBackendPossible && isThisDeviceUrl(backendUrl);

/// Shown after a restore or a wipe, when the running Memo no longer matches
/// what is on the disk. Cannot be dismissed: whatever is changed before the
/// restart would be lost.
Future<void> showFullRestartDialog(
  BuildContext context, {
  required String title,
  required String body,
}) => showDialog<void>(
  context: context,
  barrierDismissible: false,
  builder: (_) => FullRestartDialog(title: title, body: body),
);

class FullRestartDialog extends ConsumerStatefulWidget {
  const FullRestartDialog({
    super.key,
    required this.title,
    required this.body,
    this.onFullRestart = requestFullRestart,
    this.onReload = restartApp,
  });

  final String title;
  final String body;

  /// Injectable so a test can observe them without quitting the test process.
  final void Function() onFullRestart;
  final void Function() onReload;

  @override
  ConsumerState<FullRestartDialog> createState() => _FullRestartDialogState();
}

class _FullRestartDialogState extends ConsumerState<FullRestartDialog> {
  bool _busy = false;

  Future<void> _restart() async {
    setState(() => _busy = true);
    // Lets the backend close its databases and engines before the app quits.
    await ref.read(apiClientProvider).shutdown();
    widget.onFullRestart();
  }

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    final here = canRestartBackend(
      isWeb: kIsWeb,
      backendUrl: ref.watch(backendUrlProvider),
    );
    return PopScope(
      canPop: false,
      child: AlertDialog(
        backgroundColor: theme.bgPanel,
        title: Text(
          widget.title,
          style: TextStyle(color: theme.textMain, fontWeight: FontWeight.bold),
        ),
        content: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(
                widget.body,
                style: TextStyle(color: theme.textMain, fontSize: 13.5),
              ),
              const SizedBox(height: 12),
              Text(
                L10n.t(here ? 'backup_restart_here' : 'backup_restart_elsewhere'),
                style: TextStyle(color: theme.textDim, fontSize: 13),
              ),
            ],
          ),
        ),
        actions: [
          FilledButton(
            onPressed: _busy ? null : (here ? _restart : widget.onReload),
            child: Text(
              L10n.t(
                here
                    ? 'backup_restart_now'
                    : (kIsWeb
                          ? 'backup_restart_reload'
                          : 'backup_restart_close_app'),
              ),
            ),
          ),
        ],
      ),
    );
  }
}
