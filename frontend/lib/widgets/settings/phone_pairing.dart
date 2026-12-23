import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:qr_flutter/qr_flutter.dart';

import '../../core/clipboard_copy.dart';
import '../../core/friendly_error.dart';
import '../../core/l10n.dart';
import '../../core/pairing_link.dart';
import '../../core/theme.dart';
import '../../providers/chat_provider.dart';

/// "Use Memo on your phone" in the remote-access status card: one question,
/// then a QR code that connects a phone in the same Wi-Fi.
class PhonePairingButton extends ConsumerStatefulWidget {
  const PhonePairingButton({
    super.key,
    required this.status,
    required this.onChanged,
  });

  /// The answer of GET /api/remote-access the card is drawn from.
  final Map<String, dynamic> status;

  /// Called when the network was opened or a device was added.
  final VoidCallback onChanged;

  @override
  ConsumerState<PhonePairingButton> createState() => _PhonePairingButtonState();
}

class _PhonePairingButtonState extends ConsumerState<PhonePairingButton> {
  bool _busy = false;

  /// Sign-in is switched off: whoever reaches Memo is in.
  bool get _noSignIn => widget.status['auth_mode'] == 'none';

  Future<bool> _askToOpenNetwork() async {
    final yes = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(L10n.t('phone_pair_ask_title')),
        content: Text(L10n.t(_noSignIn
            ? 'phone_pair_ask_body_no_signin'
            : 'phone_pair_ask_body')),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(ctx).pop(false),
            child: Text(L10n.t('cancel')),
          ),
          TextButton(
            onPressed: () => Navigator.of(ctx).pop(true),
            child: Text(L10n.t('phone_pair_ask_yes')),
          ),
        ],
      ),
    );
    return yes == true;
  }

  Future<void> _start() async {
    final api = ref.read(apiClientProvider);
    final open = widget.status['network_open'] == true;
    if (!open && !await _askToOpenNetwork()) return;
    if (!mounted) return;
    setState(() => _busy = true);
    try {
      // A device token only signs in where the server accepts one. It comes
      // before the network is opened: opening it without any device makes the
      // backend add one of its own that nobody asked for.
      final mode = widget.status['auth_mode'];
      final token = mode == 'token' || mode == 'token_password'
          ? await api.createRemoteDevice(L10n.t('phone_pair_device_name'))
          : '';
      // Also when it is open already, for a tunnel or a Swarm room: from now on
      // it is open for the phone too and stays so when the tunnel or the room
      // ends. Port 0: whichever one the backend listens on now.
      var staysOpen = open; // nobody was asked, so the code window says it
      try {
        await api.setRemoteAccess(true, 0);
      } on DioException catch (e) {
        // Not for a restricted account to decide; the address works all the same.
        if (!open || e.response?.statusCode != 403) rethrow;
        staysOpen = false;
      }
      final status = await api.getRemoteAccess();
      final addresses = homeNetworkAddresses(
        (status['addresses'] as List?)?.whereType<String>() ?? const [],
      );
      if (!mounted) return;
      if (addresses.isEmpty) {
        _say(L10n.t('phone_pair_no_address'));
      } else {
        setState(() => _busy = false); // the waiting is over, the code is there
        await showDialog<void>(
          context: context,
          builder: (_) => PhonePairingDialog(
            addresses: addresses,
            token: token,
            noSignIn: _noSignIn,
            staysOpen: staysOpen,
          ),
        );
      }
    } catch (e) {
      if (mounted) {
        _say(L10n.t('remote_action_failed', {
          'e': FriendlyError.describeGeneric(e),
        }));
      }
    } finally {
      if (mounted) {
        setState(() => _busy = false);
        widget.onChanged();
      }
    }
  }

  void _say(String text) {
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(text)));
  }

  @override
  Widget build(BuildContext context) {
    return OutlinedButton.icon(
      onPressed: _busy ? null : _start,
      icon: _busy
          ? const SizedBox(
              width: 16,
              height: 16,
              child: CircularProgressIndicator(strokeWidth: 2),
            )
          : const Icon(Icons.qr_code_2_rounded, size: 18),
      label: Text(L10n.t('phone_pair_btn')),
    );
  }
}

/// The QR code with the address and, where the server takes one, the token.
class PhonePairingDialog extends StatefulWidget {
  const PhonePairingDialog({
    super.key,
    required this.addresses,
    required this.token,
    this.noSignIn = false,
    this.staysOpen = false,
  });

  final List<String> addresses;
  final String token;

  /// Nobody has to sign in on this server.
  final bool noSignIn;

  /// Say that Memo now stays open to the network.
  final bool staysOpen;

  @override
  State<PhonePairingDialog> createState() => _PhonePairingDialogState();
}

class _PhonePairingDialogState extends State<PhonePairingDialog> {
  late String _address = widget.addresses.first;
  bool _copied = false;

  Future<void> _copy(String link) async {
    final ok = await copyToClipboard(link);
    if (mounted) setState(() => _copied = ok);
  }

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    final link = PairingLink(_address, widget.token).toString();
    final hint = TextStyle(fontSize: 13, height: 1.45, color: theme.textDim);
    return AlertDialog(
      title: Text(L10n.t('phone_pair_title')),
      content: SizedBox(
        width: 360,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(L10n.t('phone_pair_steps'), style: hint),
              const SizedBox(height: 14),
              Center(
                child: Container(
                  // White in every theme: cameras read dark on light.
                  padding: const EdgeInsets.all(14),
                  decoration: BoxDecoration(
                    color: Colors.white,
                    borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
                  ),
                  child: SizedBox(
                    width: 200,
                    height: 200,
                    child: QrImageView(
                      data: link,
                      version: QrVersions.auto,
                      size: 200,
                      backgroundColor: Colors.white,
                    ),
                  ),
                ),
              ),
              const SizedBox(height: 14),
              if (widget.addresses.length > 1) ...[
                Text(L10n.t('phone_pair_which_address'), style: hint),
                DropdownButton<String>(
                  value: _address,
                  isExpanded: true,
                  items: [
                    for (final a in widget.addresses)
                      DropdownMenuItem(value: a, child: Text(a)),
                  ],
                  onChanged: (a) => setState(() {
                    _address = a ?? _address;
                    _copied = false;
                  }),
                ),
                const SizedBox(height: 8),
              ],
              SelectableText(
                link,
                style: TextStyle(
                  fontFamily: MemoTheme.monoFont,
                  fontSize: 12,
                  color: theme.textMain,
                ),
              ),
              TextButton.icon(
                onPressed: () => _copy(link),
                icon: const Icon(Icons.copy_rounded, size: 16),
                label: Text(L10n.t(_copied ? 'phone_pair_copied' : 'phone_pair_copy')),
              ),
              const SizedBox(height: 6),
              Text(
                L10n.t(widget.noSignIn
                    ? 'remote_signin_none'
                    : widget.token.isEmpty
                        ? 'phone_pair_password_note'
                        : 'phone_pair_secret_note'),
                style: hint,
              ),
              const SizedBox(height: 8),
              if (widget.staysOpen) ...[
                Text(L10n.t('phone_pair_stays_open'), style: hint),
                const SizedBox(height: 8),
              ],
              Text(L10n.t('phone_pair_trouble'), style: hint),
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: Text(L10n.t('close')),
        ),
      ],
    );
  }
}
