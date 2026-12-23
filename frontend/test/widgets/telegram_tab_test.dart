import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart' show apiClientProvider;
import 'package:memo_flutter/widgets/settings/tabs/telegram_tab.dart';

class _Api extends MemoApiClient {
  _Api(this.extra) : super(baseUrl: 'http://127.0.0.1:1');
  final Map<String, dynamic> extra;

  @override
  Future<Map<String, dynamic>> getTelegramStatus() async => {
        'configured': true,
        'connected': true,
        'reconnecting': true,
        'bot_username': 'memo_test_bot',
        'owner_linked': true,
        'owner_name': 'Owner',
        ...extra,
      };

  int codes = 0;

  @override
  Future<Map<String, dynamic>> telegramPairingCode() async {
    codes++;
    return {'code': '01234$codes', 'expires_in_seconds': 600};
  }
}

/// Builds [child] once the gate is open, and keeps it open, as AppShell does.
class _AfterGate extends ConsumerWidget {
  const _AfterGate({required this.child});
  final Widget child;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final open = ref.watch(authGateProvider).valueOrNull?.state == AuthGateState.ok;
    return open ? child : const SizedBox.shrink();
  }
}

Future<void> _pump(WidgetTester tester, Map<String, dynamic> extra) async {
  L10n.setLocale(MemoLocale.en);
  tester.view.physicalSize = const Size(900, 1200);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    ProviderScope(
      overrides: [
        apiClientProvider.overrideWithValue(_Api(extra)),
        authGateProvider.overrideWith((ref) => Stream.value(const AuthGateInfo(AuthGateState.ok))),
      ],
      child: const MaterialApp(home: Scaffold(body: _AfterGate(child: TelegramTab()))),
    ),
  );
  await tester.pump();
  await tester.pump();
  await tester.pump(const Duration(milliseconds: 50));
}

void main() {
  testWidgets('without an owner the code to send is shown, and a new one on request', (tester) async {
    await _pump(tester, {'reconnecting': false, 'owner_linked': false, 'owner_name': ''});
    expect(find.text('012341'), findsOneWidget);
    expect(find.text(L10n.t('telegram_pair_open')), findsOneWidget);

    await tester.pump(const Duration(seconds: 601));
    await tester.pump();
    expect(find.text('012341'), findsNothing);
    await tester.tap(find.text(L10n.t('telegram_pair_new_code')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 50));
    expect(find.text('012342'), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('a paused bot offers to resume, not to pause again', (tester) async {
    await _pump(tester, {'paused': true, 'connected': false, 'reconnecting': false});
    expect(find.text(L10n.t('channel_resume')), findsOneWidget);
    expect(find.text(L10n.t('telegram_pause')), findsNothing);
    expect(find.text(L10n.t('telegram_paused_desc')), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('a lost connection is said in plain words, not as a raw error', (tester) async {
    await _pump(tester, {'last_error': 'telegram getUpdates: dial tcp: no such host', 'last_error_code': 'offline'});
    expect(find.text(L10n.t('telegram_error_offline')), findsOneWidget);
    expect(find.textContaining('dial tcp'), findsNothing);
    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('an error without a known code is still shown', (tester) async {
    await _pump(tester, {'last_error': 'telegram getUpdates: something new', 'last_error_code': 'error'});
    expect(find.text('telegram getUpdates: something new'), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });
}
