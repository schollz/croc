"""Test-only P-384 configuration adapter for two independent upstream references.

No croc, schollz/pqpake, CIRCL, or Noble code executes in this process.
Use an activated SageMath Python environment; see README.md for pinned sources.
"""
import argparse
import json
import os
import sys

parser = argparse.ArgumentParser()
parser.add_argument('--pqpake-ref', required=True)
parser.add_argument('--cpace-ref', required=True)
args = parser.parse_args()
sys.path[:0] = [os.path.join(args.pqpake_ref, 'poc'), os.path.join(args.cpace_ref, 'poc'),
               os.path.join(args.cpace_ref, 'poc', 'sagelib')]
from sagelib.CPace_weierstrass import G_ShortWeierstrass, cpace_map_for_nist_p384
from sagelib.CPace_hashing import H_SHA384
from params import cpaceoquake_configuration
from ml_bua_skem import MLBUASKEM1024
from drbg import UnsafeDRBG
from cpaceoquake import (cpaceoquake_init, cpaceoquake_respond,
                        cpaceoquake_initiator_finish, cpaceoquake_responder_finish)


class P384Adapter:
    """Adapt group method signatures and distinguish scalar/point byte sizes."""
    def __init__(self):
        self.group = G_ShortWeierstrass(cpace_map_for_nist_p384)
        self.field_size_bytes = 97  # Reference combiner uses this as wire point size.
        self.I = self.group.I
        self.DSI = self.group.DSI

    def calculate_generator(self, *args):
        return bytes(self.group.calculate_generator(*args))

    def sample_scalar(self, rng, label):
        # Use the CPace reference's 96-byte reduction with the caller's test RNG.
        value = int.from_bytes(rng.random_bytes(96, label), 'little') % int(self.group.p)
        if value == 0:
            return self.sample_scalar(rng, label)
        return value.to_bytes(48, 'big')

    def scalar_mult(self, *args):
        return bytes(self.group.scalar_mult(*args))

    def scalar_mult_vfy(self, *args):
        return bytes(self.group.scalar_mult_vfy(*args))


params = cpaceoquake_configuration(P384Adapter(), H_SHA384(), MLBUASKEM1024(),
    bytes.fromhex('1c8604e01071bc2bee8e4132399ded88a9f83c23ed8ab7130d2d2e0b597c0fb5'))
states = {}
next_handle = 0
for line in sys.stdin:
    q = json.loads(line)
    answer = {'id': q.get('id')}
    try:
        p, pub, sec, msg = (bytes.fromhex(q.get(k, '')) for k in ('password', 'public', 'secret', 'message'))
        op = q['op']
        if op in ('start', 'respond'):
            rng = UnsafeDRBG(bytes.fromhex(q['seed']) if q.get('seed') else os.urandom(32))
            if op == 'start':
                state, msg = cpaceoquake_init(params, p, pub, sec, rng)
            else:
                state, msg = cpaceoquake_respond(params, p, pub, sec, msg, rng)
            next_handle += 1
            states[next_handle] = (op, state, p, pub, sec, rng)
            answer.update(handle=next_handle, message=msg.hex())
        elif op.startswith('finish-'):
            role, state, p, pub, sec, rng = states.pop(q['handle'])
            if op == 'finish-initiator':
                assert role == 'start'
                key, msg, th = cpaceoquake_initiator_finish(params, p, pub, sec, state, msg, rng)
                answer['message'] = msg.hex()
            else:
                assert role == 'respond'
                key, th = cpaceoquake_responder_finish(params, state, msg, rng)
            answer.update(key=key.hex(), transcript=th.hex())
        elif op == 'destroy':
            states.pop(q['handle'], None)
        else:
            raise ValueError('unknown operation')
    except Exception as e:
        answer['error'] = type(e).__name__ + ': ' + str(e)
    print(json.dumps(answer), flush=True)
