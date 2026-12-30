/// Exact integer minor-unit monetary formatting. Floating-point arithmetic is never used.
class MoneyFormatter {
  const MoneyFormatter._();

  static const Map<String, int> _precisions = {
    'IDR': 0,
    'JPY': 0,
    'USD': 2,
    'SGD': 2,
    'EUR': 2,
    'MYR': 2,
    'BHD': 3,
  };

  static int precisionFor(String currency) =>
      _precisions[currency.trim().toUpperCase()] ?? 2;

  static String format(int minorUnits, String currency) {
    final code = currency.trim().toUpperCase();
    final precision = precisionFor(code);
    final isNeg = minorUnits < 0;
    final absVal = isNeg ? -minorUnits : minorUnits;

    final int scale = _pow10(precision);
    final major = absVal ~/ scale;
    final minor = absVal % scale;

    final majorFormatted = _groupThousands(major, code == 'IDR' ? '.' : ',');
    final sign = isNeg ? '-' : '';
    final prefix = code == 'IDR' ? 'Rp ' : '$code ';

    if (precision == 0) {
      return '$sign$prefix$majorFormatted';
    }
    final minorStr = minor.toString().padLeft(precision, '0');
    final decSep = code == 'IDR' ? ',' : '.';
    return '$sign$prefix$majorFormatted$decSep$minorStr';
  }

  static int _pow10(int n) {
    var result = 1;
    for (var i = 0; i < n; i++) {
      result *= 10;
    }
    return result;
  }

  static String _groupThousands(int value, String sep) {
    final digits = value.toString();
    final buf = StringBuffer();
    for (var i = 0; i < digits.length; i++) {
      final posFromRight = digits.length - i;
      buf.write(digits[i]);
      if (posFromRight > 1 && posFromRight % 3 == 1) {
        buf.write(sep);
      }
    }
    return buf.toString();
  }
}
