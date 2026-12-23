import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/search_fold.dart';

void main() {
  test('Turkish letters and case do not matter', () {
    expect(foldForSearch('HAFIZA'), 'hafiza');
    expect(foldForSearch('Hafıza'), 'hafiza');
    expect(foldForSearch('İzin ŞİFRE Güçlü'), 'izin sifre guclu');
  });

  test('every word has to begin a word of the text', () {
    expect(matchesWordStarts('Google ile giriş', 'giris google'), isTrue);
    expect(matchesWordStarts('Dil / Language', 'lang'), isTrue);
    expect(matchesWordStarts('Adres', 'res'), isFalse);
    expect(matchesWordStarts('Google Drive', 'google mail'), isFalse);
    expect(matchesWordStarts('Google Drive', '  '), isFalse);
  });
}
