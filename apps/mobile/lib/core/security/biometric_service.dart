import 'package:local_auth/local_auth.dart';

abstract class BiometricAuthService {
  Future<bool> isSupported();
  Future<bool> authenticate({required String reason});
}

class LocalBiometricAuthService implements BiometricAuthService {
  LocalBiometricAuthService({LocalAuthentication? localAuth})
      : _auth = localAuth ?? LocalAuthentication();

  final LocalAuthentication _auth;

  @override
  Future<bool> isSupported() async {
    try {
      final canCheck = await _auth.canCheckBiometrics;
      final supported = await _auth.isDeviceSupported();
      return canCheck || supported;
    } catch (_) {
      return false;
    }
  }

  @override
  Future<bool> authenticate({required String reason}) async {
    try {
      return await _auth.authenticate(
        localizedReason: reason,
        options: const AuthenticationOptions(
          biometricOnly: false,
          stickyAuth: true,
        ),
      );
    } catch (_) {
      return false;
    }
  }
}

class FakeBiometricAuthService implements BiometricAuthService {
  FakeBiometricAuthService({this.shouldSucceed = true});

  bool shouldSucceed;

  @override
  Future<bool> isSupported() async => true;

  @override
  Future<bool> authenticate({required String reason}) async => shouldSucceed;
}
