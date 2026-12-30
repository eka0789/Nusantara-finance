import 'package:flutter/foundation.dart';

class AppConfig {
  const AppConfig({
    required this.apiBaseUrl,
    required this.deepLinkScheme,
    required this.environment,
  });

  final String apiBaseUrl;
  final String deepLinkScheme;
  final String environment;

  factory AppConfig.fromEnvironment() {
    const baseUrl = String.fromEnvironment(
      'API_BASE_URL',
      defaultValue: 'http://10.0.2.2:18080',
    );
    const env = String.fromEnvironment(
      'APP_ENV',
      defaultValue: 'development',
    );
    final uri = Uri.tryParse(baseUrl);
    if ((kReleaseMode || env != 'development') && (uri == null || uri.scheme != 'https')) {
      throw StateError('API_BASE_URL must use https:// in non-development/release builds');
    }
    return const AppConfig(
      apiBaseUrl: baseUrl,
      deepLinkScheme: String.fromEnvironment(
        'DEEP_LINK_SCHEME',
        defaultValue: 'nusantara',
      ),
      environment: env,
    );
  }
}
