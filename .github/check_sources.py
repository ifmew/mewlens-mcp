"""The public tree contains source and documentation only. Never log file contents."""
from pathlib import Path
import re
import subprocess

tracked = subprocess.check_output(["git", "ls-files", "-z"]).split(b"\0")
blocked_dirs = {".local", "build", "dist", "node_modules", "k40-tailcat", ".venv"}
private_suffixes = {".env", ".key", ".pem", ".p12", ".jks", ".keystore", ".pass",
                    ".cer", ".pfx", ".log", ".sqlite", ".bin", ".zip", ".apk", ".exe",
                    ".png", ".jpg", ".jpeg", ".webp", ".heic", ".wav", ".mp4"}
embedded = re.compile(rb"data:(?:image|audio|video)/[^,]{1,80};base64,[A-Za-z0-9+/]{80,}", re.I)

for name in filter(None, tracked):
    path = Path(name.decode("utf-8"))
    if (blocked_dirs.intersection(part.lower() for part in path.parts)
            or path.suffix.lower() in private_suffixes
            or path.name.lower().startswith((".env", "k40-bench"))
            or path.is_symlink() or not path.is_file()):
        raise SystemExit("Unexpected file in source tree. Review the Git index locally.")
    data = path.read_bytes()
    if b"\0" in data or embedded.search(data):
        raise SystemExit("Binary or embedded media found. Check locally before publishing.")
    try:
        data.decode("utf-8")
    except UnicodeDecodeError:
        raise SystemExit("Non-UTF-8 data in the public source tree.") from None
print("Source tree contains only text files.")
