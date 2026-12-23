import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/screens/swarm_screen.dart';

void main() {
  bool? answer;

  Future<void> ask(WidgetTester tester, {required bool noLogin}) async {
    answer = null;
    await tester.pumpWidget(
      MaterialApp(
        home: Builder(
          builder: (context) => TextButton(
            onPressed: () async =>
                answer = await askToOpenNetworkForSwarm(context, noLogin: noLogin),
            child: const Icon(Icons.add),
          ),
        ),
      ),
    );
    await tester.tap(find.byIcon(Icons.add));
    await tester.pumpAndSettle();
  }

  testWidgets('a room says that it opens the network, and no means no', (tester) async {
    await ask(tester, noLogin: false);
    expect(find.text(L10n.t('swarm_network_body')), findsOneWidget);
    expect(find.text(L10n.t('swarm_network_no_login')), findsNothing);
    await tester.tap(find.text(L10n.t('cancel')));
    await tester.pumpAndSettle();
    expect(answer, isFalse);
  });

  testWidgets('without a login it says who can get in', (tester) async {
    await ask(tester, noLogin: true);
    expect(find.text(L10n.t('swarm_network_no_login')), findsOneWidget);
    await tester.tap(find.text(L10n.t('swarm_network_open')));
    await tester.pumpAndSettle();
    expect(answer, isTrue);
  });
}
