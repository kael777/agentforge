"""Run Bash and Python tests in an isolated Linux container on any Docker host."""
from pathlib import Path
import subprocess


def main():
    devops = Path(__file__).resolve().parents[1]
    mounts = []
    for folder in ("scripts", "tests", "systemd"):
        mounts += ["--mount", f"type=bind,source={devops / folder},"
                   f"target=/work/devops/{folder},readonly"]
    subprocess.run(["docker", "run", "--rm", "--network", "none", *mounts,
                    "-w", "/work", "python:3.12-slim", "python3", "-B", "-m",
                    "unittest", "discover", "-s", "devops/tests", "-v"], check=True)


if __name__ == "__main__":
    main()
