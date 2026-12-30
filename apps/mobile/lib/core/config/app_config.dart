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
    return const AppConfig(
      apiBaseUrl: String.fromEnvironment(
        'API_BASE_URL',
        defaultValue: 'http://10.0.2.2:18080',
      ),
      deepLinkScheme: String.fromEnvironment(
        'DEEP_LINK_SCHEME',
        defaultValue: 'nusantara',
      ),
      environment: String.fromEnvironment(
        'APP_ENV',
        defaultValue: 'development',
      ),
    );
  }
}
