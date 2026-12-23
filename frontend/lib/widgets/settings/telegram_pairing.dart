import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:url_launcher/url_launcher.dart';

import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../providers/chat_provider.dart' show apiClientProvider;

/// Shows the code that makes its sender the owner of the bot. Anybody can write
/// to a Telegram bot, so only somebody who can read this screen may own it.
class TelegramPairing extends ConsumerStatefulWidget {
  final String botUsername;

  /// Whether the backend still takes the code. It drops it after a few wrong ones.
  final bool active;

  const TelegramPairing({super.key, required this.botUsername, required this.active});

  @override
  ConsumerState<TelegramPairing> createState() => _TelegramPairingState();
}

class _TelegramPairingState extends ConsumerState<TelegramPairing> {
  String? _code;
  bool _loading = false;
  bool _failed = false;
  Timer? _expiry;

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void didUpdateWidget(TelegramPairing old) {
    super.didUpdateWidget(old);
    if (old.active && !widget.active) _code = null;
  }

  @override
  void dispose() {
    _expiry?.cancel();
    super.dispose();
  }

  Future<void> _load() async {
    if (_loading) return;
    _loading = true;
    _failed = false;
    try {
      final data = await ref.read(apiClientProvider).telegramPairingCode();
      if (!mounted) return;
      final code = data['code'];
      final seconds = data['expires_in_seconds'];
      setState(() {
        _loading = false;
        _code = code is String && code.isNotEmpty ? code : null;
        _failed = _code == null;
      });
      _expiry?.cancel();
      _expiry = Timer(Duration(seconds: seconds is num ? seconds.toInt() : 600), () {
        if (mounted) setState(() => _code = null);
      });
    } catch (_) {
      if (mounted) {
        setState(() {
          _loading = false;
          _failed = true;
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    final dim = TextStyle(fontSize: 12, height: 1.45, color: theme.textDim);
    final code = _code;
    if (code == null) {
      return Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          if (!_loading)
            Text(L10n.t(_failed ? 'telegram_pair_failed' : 'telegram_pair_expired'), style: dim),
          TextButton.icon(
            onPressed: _loading
                ? null
                : () {
                    _load();
                    setState(() {});
                  },
            icon: const Icon(Icons.refresh, size: 16),
            label: Text(L10n.t('telegram_pair_new_code')),
          ),
        ],
      );
    }
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text(L10n.t('telegram_owner_waiting_desc'), style: dim),
        const SizedBox(height: 12),
        SelectableText(
          code,
          style: TextStyle(
            fontSize: 26,
            fontWeight: FontWeight.w700,
            letterSpacing: 6,
            fontFamily: MemoTheme.monoFont,
            color: theme.textMain,
          ),
        ),
        const SizedBox(height: 8),
        Wrap(
          spacing: 8,
          runSpacing: 4,
          children: [
            if (widget.botUsername.isNotEmpty)
              FilledButton.icon(
                onPressed: () => launchUrl(
                  Uri.parse('https://t.me/${widget.botUsername}?start=$code'),
                  mode: LaunchMode.externalApplication,
                ),
                icon: const Icon(Icons.open_in_new, size: 16),
                label: Text(L10n.t('telegram_pair_open')),
              ),
            TextButton.icon(
              onPressed: () async {
                await Clipboard.setData(ClipboardData(text: code));
                if (!context.mounted) return;
                ScaffoldMessenger.maybeOf(context)
                    ?.showSnackBar(SnackBar(content: Text(L10n.t('copied'))));
              },
              icon: const Icon(Icons.copy, size: 16),
              label: Text(L10n.t('copy')),
            ),
          ],
        ),
        const SizedBox(height: 6),
        Text(L10n.t('telegram_pair_hint'), style: dim),
      ],
    );
  }
}
