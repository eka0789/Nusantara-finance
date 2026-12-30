import 'package:flutter_test/flutter_test.dart';
import 'package:nusantara_finance_mobile/core/money/money_formatter.dart';

void main() {
  test('formats integer minor units with currency-specific precision', () {
    expect(MoneyFormatter.format(1250000, 'IDR'), 'Rp 1.250.000');
    expect(MoneyFormatter.format(0, 'IDR'), 'Rp 0');
    expect(MoneyFormatter.format(-50000, 'IDR'), '-Rp 50.000');
    expect(MoneyFormatter.format(12550, 'USD'), 'USD 125.50');
    expect(MoneyFormatter.format(10025, 'BHD'), 'BHD 10.025');
  });
}
