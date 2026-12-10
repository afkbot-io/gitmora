"""Prepare an isolated OpenCode config with the installed test dependencies."""
from pathlib import Path
from shutil import copyfile


ROOT = Path(__file__).resolve().parent.parent


def prepare_opencode_dependencies(config_dir: Path) -> None:
    """Reuse the pinned test dependencies installed with npm ci."""
    modules = ROOT / "node_modules"
    if not (modules / "@opencode-ai/plugin/package.json").is_file():
        raise RuntimeError("Run npm ci before testing OpenCode")
    config_dir.mkdir(parents=True, exist_ok=True)
    (config_dir / "node_modules").symlink_to(modules, target_is_directory=True)
    copyfile(ROOT / "package.json", config_dir / "package.json")
    copyfile(ROOT / "package-lock.json", config_dir / "package-lock.json")
