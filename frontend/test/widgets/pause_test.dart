import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart' show apiClientProvider;
import 'package:memo_flutter/widgets/pause_strip.dart';
import 'package:memo_flutter/widgets/settings/pause_card.dart';
import 'package:memo_flutter/widgets/settings/tabs/whatsapp_tab.dart';

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://127.0.0.1:1');
  bool paused = false;

  @override
  Future<bool> getEverythingPaused() async => paused;

  @override
  Future<bool> setEverythingPaused(bool value) async => paused = value;

  @override
  Future<Map<String, dynamic>> getWhatsAppStatus() async => {'initialized': false, 'paused': true};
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

Future<void> _pump(WidgetTester tester, _Api api, Widget child) async {
  L10n.setLocale(MemoLocale.en);
  tester.view.physicalSize = const Size(400, 900);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    ProviderScope(
      overrides: [
        apiClientProvider.overrideWithValue(api),
        authGateProvider.overrideWith((ref) => Stream.value(const AuthGateInfo(AuthGateState.ok))),
      ],
      child: MaterialApp(home: Scaffold(body: _AfterGate(child: child))),
    ),
  );
  await tester.pump();
  await tester.pump();
  await tester.pump(const Duration(milliseconds: 50));
}

void main() {
  testWidgets('the strip appears while Memo is paused and can end it', (tester) async {
    final api = _Api();
    await _pump(tester, api, const Column(children: [PauseCard(), PauseStrip()]));
    expect(find.text(L10n.t('pause_strip')), findsNothing);

    await tester.tap(find.byType(Switch));
    await tester.pump();
    await tester.pump();
    expect(api.paused, isTrue);
    expect(find.text(L10n.t('pause_strip')), findsOneWidget);

    await tester.tap(find.text(L10n.t('channel_resume')));
    await tester.pump();
    await tester.pump();
    expect(api.paused, isFalse);
    expect(find.text(L10n.t('pause_strip')), findsNothing);
    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('a paused WhatsApp offers to resume, not a new QR code', (tester) async {
    await _pump(tester, _Api(), const WhatsAppTab());
    expect(find.text(L10n.t('whatsapp_paused_title')), findsOneWidget);
    expect(find.text(L10n.t('channel_resume')), findsOneWidget);
    expect(find.text(L10n.t('preparing_qr_code')), findsNothing);
    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });
}
