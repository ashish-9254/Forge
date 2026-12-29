import sys
from pathlib import Path

# The generated code imports itself as `identity.identity_pb2`, so gen/ must be on the path.
sys.path.append(str(Path(__file__).resolve().parent.parent / "gen"))
