"""Preparse pinned upstream Sage modules, leaving their sources unchanged."""
import argparse
from pathlib import Path
from sage.repl.preparse import preparse_file
import shutil
parser=argparse.ArgumentParser()
parser.add_argument('cpace_reference')
root=Path(parser.parse_args().cpace_reference)/'poc'
out=root/'sagelib'
out.mkdir(exist_ok=True)
(out/'__init__.py').write_text('')
for folder in (root,root/'draft-irtf-cfrg-hash-to-curve/poc',root/'draft-irtf-cfrg-voprf/poc'):
 for file in folder.glob('*.sage'):
  (out/(file.stem+'.py')).write_text('from sage.all import *\n'+preparse_file(file.read_text()))
shutil.copy(root/'draft-irtf-cfrg-hash-to-curve/poc/hash_to_field.py',out/'hash_to_field.py')
print('preparsed',len(list(out.glob('*.py'))),'upstream Sage modules')
