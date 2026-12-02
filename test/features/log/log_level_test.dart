import 'package:flutter_test/flutter_test.dart';
import 'package:hiddify/features/log/model/log_level.dart';

void main() {
  test('LogLevel.choices includes warn and error', () {
    expect(
      LogLevel.choices,
      [
        LogLevel.trace,
        LogLevel.debug,
        LogLevel.info,
        LogLevel.warn,
        LogLevel.error,
      ],
    );
  });
}
