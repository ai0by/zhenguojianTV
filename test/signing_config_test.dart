import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:path/path.dart' as path;
import 'package:duanju_app/signing_config.dart';

void main() {
  late Directory tmp;

  setUp(() {
    tmp = Directory.systemTemp.createTempSync('signcfg');
  });
  tearDown(() {
    try {
      tmp.deleteSync(recursive: true);
    } catch (_) {}
  });

  test('applyFromConfig 注入档名并写缓存', () async {
    Object? injected;
    final cache = path.join(tmp.path, 'c.json');
    final ok = await SigningConfig.applyFromConfig(
      {'profile': 'v04.06.04', 'note': 'test'},
      cache,
      (p) async => injected = p,
    );
    expect(ok, true);
    expect(injected, 'v04.06.04');
    final cached = jsonDecode(File(cache).readAsStringSync());
    expect(cached['profile'], 'v04.06.04');
  });

  test('applyFromConfig 支持完整档对象', () async {
    Object? injected;
    final profile = {'name': 'custom', 'medusa21': 312, 'deviceLevel': 1};
    final ok = await SigningConfig.applyFromConfig(
      {'profile': profile},
      path.join(tmp.path, 'c.json'),
      (p) async => injected = p,
    );
    expect(ok, true);
    expect(injected, isA<Map>());
    expect((injected as Map)['name'], 'custom');
  });

  test('注入失败时不写缓存', () async {
    final cache = path.join(tmp.path, 'c.json');
    final ok = await SigningConfig.applyFromConfig(
      {'profile': 'bad'},
      cache,
      (p) async => throw StateError('rejected'),
    );
    expect(ok, false);
    expect(File(cache).existsSync(), false);
  });

  test('空配置或无 profile 键返回 false', () async {
    expect(
      await SigningConfig.applyFromConfig(null, 'x', (p) async {}),
      false,
    );
    expect(
      await SigningConfig.applyFromConfig({'note': 'x'}, 'x', (p) async {}),
      false,
    );
  });

  test('bootstrap 只等缓存注入，联网刷新不阻塞启动', () async {
    // 本地/沙箱通常无外网，但 CI runner 有真实网络——bootstrap 的后台刷新会
    // 真的拉到线上配置并覆盖注入值，让断言在 CI 假失败。用 runZoned 把
    // HttpClient 的代理指向不可达端口，稳定模拟网络不可达（_fetch 的 catch 吞异常）。
    await HttpOverrides.runZoned(
      () async {
        File(path.join(tmp.path, SigningConfig.cacheFile)).writeAsStringSync(
          jsonEncode({'profile': 'cached-profile'}),
        );
        Object? injected;
        final watch = Stopwatch()..start();
        final ok = await SigningConfig.bootstrap(
          supportDir: tmp.path,
          inject: (p) async => injected = p,
          remoteDelay: const Duration(milliseconds: 300),
        );
        watch.stop();
        expect(ok, true);
        expect(injected, 'cached-profile');
        // 联网刷新还在延迟中，bootstrap 已经返回。
        expect(watch.elapsed, lessThan(const Duration(milliseconds: 300)));
        // 让后台刷新跑完（网络不可达，不会覆盖注入）。
        await Future<void>.delayed(const Duration(milliseconds: 600));
        expect(injected, 'cached-profile');
      },
      createHttpClient: (context) {
        final client = HttpClient(context: context);
        client.findProxy = (_) => 'PROXY 127.0.0.1:1';
        return client;
      },
    );
  });
}
