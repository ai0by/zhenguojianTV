import 'dart:convert';

import 'package:duanju_app/favorite_folders.dart';
import 'package:duanju_app/local_store.dart';
import 'package:duanju_app/models.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:shared_preferences_platform_interface/shared_preferences_platform_interface.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  const drama = Drama(id: 'hongguo:1', source: 'hongguo', title: '甲剧');
  const next = Drama(id: 'hongguo:2', source: 'hongguo', title: '乙剧');

  Future<(LocalStore, InMemorySharedPreferencesStore)> create([
    Map<String, Object> initial = const {},
  ]) async {
    SharedPreferences.resetStatic();
    final platform = InMemorySharedPreferencesStore.withData({
      for (final entry in initial.entries) 'flutter.${entry.key}': entry.value,
    });
    SharedPreferencesStorePlatform.instance = platform;
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    return (store, platform);
  }

  Future<LocalStore> restart(
    InMemorySharedPreferencesStore platform,
  ) async {
    SharedPreferences.resetStatic();
    SharedPreferencesStorePlatform.instance = platform;
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    return store;
  }

  test('legacy favorites migrate into the default folder', () async {
    final (store, _) = await create({
      'favorites': jsonEncode([drama.toJson()]),
    });
    expect(store.favoriteFolders.single.isDefault, isTrue);
    expect(store.favoriteFolderId(drama.id), FavoriteFolder.defaultId);
    expect(store.favoritesInFolder(FavoriteFolder.defaultId).single.id, drama.id);
  });

  test('create, assign, move, rename and delete folders', () async {
    final (store, platform) = await create();
    final folder = await store.createFavoriteFolder(' 周末看 ');
    expect(folder.name, '周末看');
    await expectLater(
      store.createFavoriteFolder('周末看'),
      throwsStateError,
    );
    await expectLater(
      store.createFavoriteFolder('默认收藏夹'),
      throwsStateError,
    );
    await store.toggleFavorite(drama, folderId: folder.id);
    await store.toggleFavorite(next);
    expect(store.favoriteFolderCount(folder.id), 1);
    expect(store.favoriteFolderCount(FavoriteFolder.defaultId), 1);
    await store.moveFavorite(next.id, folder.id);
    expect(store.favoritesInFolder(folder.id).length, 2);
    await store.renameFavoriteFolder(folder.id, '慢慢看');
    expect(store.favoriteFolderOf(drama.id).name, '慢慢看');
    await expectLater(
      store.deleteFavoriteFolder(FavoriteFolder.defaultId),
      throwsStateError,
    );
    await expectLater(
      store.renameFavoriteFolder(FavoriteFolder.defaultId, '改名'),
      throwsStateError,
    );
    final restored = await restart(platform);
    expect(restored.favoriteFolderOf(drama.id).name, '慢慢看');
    await restored.deleteFavoriteFolder(folder.id);
    expect(restored.favoriteFolders.single.isDefault, isTrue);
    expect(restored.favoriteFolderCount(FavoriteFolder.defaultId), 2);
    expect(restored.favorites.length, 2);
  });

  test('removing a favorite clears its folder assignment', () async {
    final (store, _) = await create();
    final folder = await store.createFavoriteFolder('待看');
    await store.toggleFavorite(drama, folderId: folder.id);
    await store.toggleFavorite(drama);
    expect(store.isFavorite(drama.id), isFalse);
    await store.toggleFavorite(drama);
    expect(store.favoriteFolderId(drama.id), FavoriteFolder.defaultId);
  });

  test('backup round trip keeps folders and assignments', () async {
    final (store, _) = await create();
    final folder = await store.createFavoriteFolder('备份夹');
    await store.toggleFavorite(drama, folderId: folder.id);
    final backup = await store.exportBackup();
    final (restored, _) = await create();
    await restored.importBackup(backup);
    expect(restored.favoriteFolderOf(drama.id).name, '备份夹');
  });

  test('old backup without folders imports into default folder', () async {
    final (store, _) = await create();
    await store.toggleFavorite(drama);
    final data = jsonDecode(await store.exportBackup()) as Map;
    final library = (data['libraries'] as Map)['default'] as Map;
    library.remove('favoriteFolders');
    library.remove('favoriteFolderAssignments');
    final (restored, _) = await create();
    await restored.importBackup(jsonEncode(data));
    expect(restored.favoriteFolderId(drama.id), FavoriteFolder.defaultId);
  });

  test('batch move and batch remove favorites', () async {
    final (store, platform) = await create();
    const third = Drama(id: 'hema:3', source: 'hema', title: '丙剧');
    final folder = await store.createFavoriteFolder('批量夹');
    await store.toggleFavorite(drama);
    await store.toggleFavorite(next);
    await store.toggleFavorite(third);
    expect(
      await store.moveFavorites([drama.id, next.id, 'missing:9'], folder.id),
      2,
    );
    expect(store.favoriteFolderCount(folder.id), 2);
    expect(store.favoriteFolderId(third.id), FavoriteFolder.defaultId);
    await expectLater(
      store.moveFavorites([third.id], 'folder-missing'),
      throwsStateError,
    );
    expect(
      await store.moveFavorites([drama.id], FavoriteFolder.defaultId),
      1,
    );
    expect(store.favoriteFolderId(drama.id), FavoriteFolder.defaultId);
    final restored = await restart(platform);
    expect(restored.favoriteFolderId(next.id), folder.id);
    expect(
      await restored.removeFavorites([next.id, third.id, 'missing:9']),
      2,
    );
    expect(restored.favorites.single.id, drama.id);
    expect(restored.following(next.id), isNull);
    await restored.toggleFavorite(next);
    expect(restored.favoriteFolderId(next.id), FavoriteFolder.defaultId);
    expect(await restored.removeFavorites(const []), 0);
    expect(await restored.moveFavorites(const [], folder.id), 0);
  });
}
