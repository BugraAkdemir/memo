import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/widgets/delete_messages_dialog.dart';

void main() {
  Future<List<bool?>> open(WidgetTester tester) async {
    L10n.setLocale(MemoLocale.en);
    final answers = <bool?>[];
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
        body: Builder(
          builder: (context) => TextButton(
            onPressed: () async => answers.add(await confirmDisconnect(
              context,
              title: 'title',
              body: 'body',
              checkbox: 'also delete',
              action: 'go',
            )),
            child: const Icon(Icons.logout),
          ),
        ),
      ),
    ));
    await tester.tap(find.byIcon(Icons.logout));
    await tester.pumpAndSettle();
    return answers;
  }

  testWidgets('messages stay unless the box is ticked', (tester) async {
    final answers = await open(tester);
    await tester.tap(find.text('go'));
    await tester.pumpAndSettle();
    expect(answers, [false]);

    await tester.tap(find.byIcon(Icons.logout));
    await tester.pumpAndSettle();
    await tester.tap(find.byType(Checkbox));
    await tester.pumpAndSettle();
    await tester.tap(find.text('go'));
    await tester.pumpAndSettle();
    expect(answers, [false, true]);
  });

  testWidgets('cancel does nothing', (tester) async {
    final answers = await open(tester);
    await tester.tap(find.text(L10n.t('cancel')));
    await tester.pumpAndSettle();
    expect(answers, [null]);
  });
}
