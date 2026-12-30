import '../../../core/storage/secure_storage.dart';

class AuthUser {
  const AuthUser({
    required this.id,
    required this.email,
    required this.status,
    required this.mfaEnabled,
  });

  final String id;
  final String email;
  final String status;
  final bool mfaEnabled;

  factory AuthUser.fromJson(Map<String, dynamic> json) => AuthUser(
        id: (json['id'] as String?) ?? '',
        email: (json['email'] as String?) ?? '',
        status: (json['status'] as String?) ?? 'active',
        mfaEnabled: (json['mfaEnabled'] as bool?) ?? false,
      );
}

abstract class AuthRepository {
  Future<AuthUser> register({required String email, required String password});
  Future<StoredTokens> login({
    required String email,
    required String password,
    String? mfaCode,
  });
  Future<AuthUser> me();
  Future<void> logout();
}
