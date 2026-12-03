#!/usr/bin/env python3
"""Independent stdlib-only reference for HYBRID_HANDSHAKE.md (no Go/JS imports)."""
import hashlib, hmac, json, struct
from pathlib import Path

def f(*xs):
    return b''.join(struct.pack('<Q', len(x)) + x for x in xs)
def mac(k, m):
    return hmac.digest(k, m, 'sha256')
v = struct.pack('<Q', 3)
suite = b'croc-pake-p384-mlkem768-v1'
purpose, room = b'peer-transfer', 'vector-room-🐊'.encode()
ids = [f(b'croc/spake2/participant/v3', v, purpose, room, role) for role in [b'receiver', b'sender']]
# Schedule vectors need not have valid EC points: these stand-in PAKE bytes test
# exact framing. Live interop and ACVP tests validate the underlying primitives.
offer = f(b'croc/hybrid/wire/v1', v, suite, b'p384', b'\x00', b'{"Role":0}', bytes(i % 256 for i in range(1184)), b'', f(b'sas-v1'))
response = f(b'croc/hybrid/wire/v1', v, suite, b'p384', b'\x01', b'{"Role":1}', bytes((i+5) % 256 for i in range(1088)), bytes(range(32)), f(b'sas-v1'))
p, k, salt = bytes(range(32)), bytes(range(32,64)), bytes(range(32))
t = f(b'croc/hybrid/channel/v1', v, suite, purpose, room, b'p384', *ids, offer, response)
ikm = f(b'croc/hybrid/secrets/v1', p, k)
prk = mac(salt, ikm)
def expand(label):
    return mac(prk, f(b'croc/hybrid/keys/v1', label, t)+b'\x01')
result = dict(pakeSecret=p, kemSecret=k, salt=salt, offer=offer, response=response, identityA=ids[0], identityB=ids[1], transcript=t,
              key=expand(b'traffic'), confirmationA=mac(expand(b'confirmation-a'),t), confirmationB=mac(expand(b'confirmation-b'),t), sasRoot=expand(b'sas'), sessionID=hashlib.sha256(t).digest())
result = {name:value.hex() for name,value in result.items()}
result.update(purpose=purpose.decode(),room=room.decode(),source='Python stdlib RFC 5869 reference, generate.py')
Path(__file__).with_name('schedule.json').write_text(json.dumps(result, indent=2, ensure_ascii=False)+'\n')
