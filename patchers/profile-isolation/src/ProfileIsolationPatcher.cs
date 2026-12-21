using System.Reflection;
using System.Threading;
using BepInEx;
using BepInEx.Bootstrap;
using BepInEx.Logging;
using BepInEx.Preloader.Core.Patching;
using BepInEx.Unity.IL2CPP;
using MonoMod.RuntimeDetour;

namespace ProfileIsolation;

[PatcherPluginInfo("net.sabafly.profileisolation", "ProfileIsolationPatcher", "1.0.0")]
public sealed class ProfileIsolationPatcher : BasePatcher
{
    private const string GameAssemblyEnvVar = "BEPINEX_GAME_ASSEMBLY_PATH";
    private const string DefaultGameDataDirName = "Among Us_Data";

    private static ManualLogSource? _log;
    private static string? _profileRootDir;
    private static string? _isolatedDataPath;
    private static Hook? _chainloaderExecuteHook;
    private static Hook? _applicationDataPathHook;
    private static int _dataPathHookAttempted;

    public override void Initialize()
    {
        _log = Log;

        try
        {
            var bepInExRoot = Paths.BepInExRootPath;
            var realGameRoot = Paths.GameRootPath;
            if (string.IsNullOrEmpty(bepInExRoot) || string.IsNullOrEmpty(realGameRoot))
            {
                return;
            }

            var bepInExRootNorm = Path.TrimEndingDirectorySeparator(Path.GetFullPath(bepInExRoot));
            var profileRootDir = Path.GetDirectoryName(bepInExRootNorm);
            if (string.IsNullOrEmpty(profileRootDir))
            {
                return;
            }

            var realGameRootNorm = Path.TrimEndingDirectorySeparator(Path.GetFullPath(realGameRoot));
            var profileRootNorm = Path.TrimEndingDirectorySeparator(Path.GetFullPath(profileRootDir));
            if (string.Equals(realGameRootNorm, profileRootNorm, StringComparison.OrdinalIgnoreCase))
            {
                Log.LogDebug("BepInEx is already inside GameRoot; skipping profile isolation.");
                return;
            }

            // Capture the active game's data path before mutating Paths.GameRootPath or Paths.GameDataPath.
            var realGameDataRaw = !string.IsNullOrEmpty(Paths.GameDataPath)
                ? Paths.GameDataPath
                : Path.Combine(realGameRootNorm, DefaultGameDataDirName);

            var dataDirName = DefaultGameDataDirName;
            var detectedName = Path.GetFileName(Path.TrimEndingDirectorySeparator(realGameDataRaw));
            if (!string.IsNullOrEmpty(detectedName))
            {
                dataDirName = detectedName;
            }

            // Preserve the real GameAssembly.dll path before mutating Paths.GameRootPath
            // so BepInEx's DllImportResolver continues to resolve GameAssembly (including MS Store).
            if (string.IsNullOrEmpty(Environment.GetEnvironmentVariable(GameAssemblyEnvVar)))
            {
                var gameAssemblyCandidate = Path.Combine(realGameRootNorm, "GameAssembly.dll");
                if (File.Exists(gameAssemblyCandidate))
                {
                    Environment.SetEnvironmentVariable(GameAssemblyEnvVar, gameAssemblyCandidate);
                    Log.LogInfo($"Set {GameAssemblyEnvVar} to {gameAssemblyCandidate}");
                }
            }

            var gameRootProp = typeof(Paths).GetProperty(nameof(Paths.GameRootPath), BindingFlags.Public | BindingFlags.Static);
            if (gameRootProp is null)
            {
                Log.LogWarning("Could not find BepInEx.Paths.GameRootPath property.");
            }
            else
            {
                gameRootProp.SetValue(null, profileRootNorm);
                if (string.Equals(Paths.GameRootPath, profileRootNorm, StringComparison.Ordinal))
                {
                    Log.LogInfo($"Redirected Paths.GameRootPath: {realGameRootNorm} -> {profileRootNorm}");
                }
                else
                {
                    Log.LogWarning($"Paths.GameRootPath mutation did not take effect (current: {Paths.GameRootPath}).");
                }
            }

            _profileRootDir = profileRootNorm;
            EnsureCurrentDirectory();

            var isolatedDataDir = Path.Combine(profileRootNorm, dataDirName);
            if (IsVerifiedGameDataLink(isolatedDataDir, realGameDataRaw, out var skipReason))
            {
                var gameDataProp = typeof(Paths).GetProperty(nameof(Paths.GameDataPath), BindingFlags.Public | BindingFlags.Static);
                gameDataProp?.SetValue(null, isolatedDataDir);
                _isolatedDataPath = Path.TrimEndingDirectorySeparator(isolatedDataDir).Replace('\\', '/');
                Log.LogInfo($"Isolated GameDataPath / Application.dataPath target: {_isolatedDataPath}");
            }
            else
            {
                Log.LogWarning($"Skipping GameDataPath / Application.dataPath redirection for {isolatedDataDir} ({skipReason}); GameRootPath and CurrentDirectory remain isolated.");
            }

            var executeMethod = typeof(BaseChainloader<BasePlugin>).GetMethod(
                nameof(BaseChainloader<BasePlugin>.Execute),
                BindingFlags.Public | BindingFlags.Instance,
                null,
                Type.EmptyTypes,
                null);
            var hookMethod = typeof(ProfileIsolationPatcher).GetMethod(
                nameof(OnChainloaderExecute),
                BindingFlags.NonPublic | BindingFlags.Static);

            if (executeMethod is null || hookMethod is null)
            {
                Log.LogWarning("Could not resolve BaseChainloader<BasePlugin>.Execute hook target.");
                return;
            }

            _chainloaderExecuteHook = new Hook(executeMethod, hookMethod);
            Log.LogDebug("Installed hook on BaseChainloader<BasePlugin>.Execute.");
        }
        catch (Exception ex)
        {
            Log.LogError($"Failed to initialize profile isolation: {ex}");
        }
    }

    private static void EnsureCurrentDirectory()
    {
        if (string.IsNullOrEmpty(_profileRootDir))
        {
            return;
        }

        try
        {
            var current = Path.TrimEndingDirectorySeparator(Path.GetFullPath(Environment.CurrentDirectory));
            if (!string.Equals(current, _profileRootDir, StringComparison.OrdinalIgnoreCase))
            {
                Environment.CurrentDirectory = _profileRootDir;
                _log?.LogInfo($"Set Environment.CurrentDirectory to {_profileRootDir}");
            }
        }
        catch (Exception ex)
        {
            _log?.LogWarning($"Failed to set Environment.CurrentDirectory to {_profileRootDir}: {ex}");
        }
    }

    private static void OnChainloaderExecute(Action<BaseChainloader<BasePlugin>> orig, BaseChainloader<BasePlugin> self)
    {
        try
        {
            EnsureCurrentDirectory();
            TryInstallApplicationDataPathHook();
        }
        catch (Exception ex)
        {
            _log?.LogError($"Failed during pre-plugin profile isolation hook: {ex}");
        }
        finally
        {
            orig(self);
        }
    }

    private static void TryInstallApplicationDataPathHook()
    {
        if (string.IsNullOrEmpty(_isolatedDataPath))
        {
            return;
        }
        if (Interlocked.Exchange(ref _dataPathHookAttempted, 1) != 0)
        {
            return;
        }

        // At Chainloader.Execute time, il2cpp_init has finished and UnityEngine.CoreModule
        // has already been loaded from disk (preserving Assembly.Location for Nebula CSScript).
        // Use a pure managed MonoMod.RuntimeDetour.Hook so native GameAssembly.dll stays untouched.
        var coreModule = AppDomain.CurrentDomain
            .GetAssemblies()
            .FirstOrDefault(a => string.Equals(a.GetName().Name, "UnityEngine.CoreModule", StringComparison.OrdinalIgnoreCase))
            ?? Assembly.Load("UnityEngine.CoreModule");

        var applicationType = coreModule.GetType("UnityEngine.Application");
        var dataPathGetter = applicationType?
            .GetProperty("dataPath", BindingFlags.Public | BindingFlags.Static)?
            .GetGetMethod();
        var hookMethod = typeof(ProfileIsolationPatcher).GetMethod(
            nameof(GetIsolatedDataPathHook),
            BindingFlags.NonPublic | BindingFlags.Static);

        if (dataPathGetter is null || hookMethod is null)
        {
            _log?.LogWarning("Could not resolve UnityEngine.Application.get_dataPath; skipping Application.dataPath hook.");
            return;
        }

        _applicationDataPathHook = new Hook(dataPathGetter, hookMethod);
        _log?.LogInfo($"Installed managed hook on UnityEngine.Application.dataPath -> {_isolatedDataPath}");
    }

    private static string GetIsolatedDataPathHook(Func<string> orig) => _isolatedDataPath ?? orig();

    private static bool IsVerifiedGameDataLink(string isolatedDataDir, string realGameDataPath, out string skipReason)
    {
        skipReason = string.Empty;
        try
        {
            var dirInfo = new DirectoryInfo(isolatedDataDir);
            if (!dirInfo.Exists)
            {
                skipReason = "path does not exist";
                return false;
            }
            if ((dirInfo.Attributes & FileAttributes.ReparsePoint) == 0)
            {
                skipReason = "path is a regular directory, not a junction";
                return false;
            }

            var linkTarget = dirInfo.LinkTarget;
            if (string.IsNullOrEmpty(linkTarget))
            {
                skipReason = "reparse point has no link target";
                return false;
            }

            var resolvedDirect = Path.IsPathRooted(linkTarget)
                ? linkTarget
                : Path.GetFullPath(linkTarget, Path.GetDirectoryName(isolatedDataDir) ?? isolatedDataDir);
            if (!Directory.Exists(resolvedDirect))
            {
                skipReason = $"link target '{resolvedDirect}' does not exist";
                return false;
            }

            if (string.Equals(NormalizeWindowsPath(resolvedDirect), NormalizeWindowsPath(realGameDataPath), StringComparison.OrdinalIgnoreCase))
            {
                return true;
            }

            var finalIsolated = dirInfo.ResolveLinkTarget(returnFinalTarget: true)?.FullName;
            var expectedFinal = new DirectoryInfo(realGameDataPath).ResolveLinkTarget(returnFinalTarget: true)?.FullName ?? realGameDataPath;
            if (!string.IsNullOrEmpty(finalIsolated) &&
                Directory.Exists(finalIsolated) &&
                string.Equals(NormalizeWindowsPath(finalIsolated), NormalizeWindowsPath(expectedFinal), StringComparison.OrdinalIgnoreCase))
            {
                return true;
            }

            skipReason = $"link target '{resolvedDirect}' does not match active game data path '{realGameDataPath}'";
            return false;
        }
        catch (Exception ex)
        {
            skipReason = $"failed to verify link target: {ex.Message}";
            return false;
        }
    }

    private static string NormalizeWindowsPath(string path)
    {
        var p = path.Trim().Replace('/', '\\');
        if (p.StartsWith(@"\\?\UNC\", StringComparison.OrdinalIgnoreCase))
        {
            p = @"\\" + p[@"\\?\UNC\".Length..];
        }
        else if (p.StartsWith(@"\??\UNC\", StringComparison.OrdinalIgnoreCase))
        {
            p = @"\\" + p[@"\??\UNC\".Length..];
        }
        else if (p.StartsWith(@"\\?\", StringComparison.Ordinal))
        {
            p = p[@"\\?\".Length..];
        }
        else if (p.StartsWith(@"\??\", StringComparison.Ordinal))
        {
            p = p[@"\??\".Length..];
        }

        return Path.TrimEndingDirectorySeparator(Path.GetFullPath(p)).Replace('/', '\\');
    }
}
