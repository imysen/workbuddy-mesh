"""Upload public Vite chunks only. No bucket ACL changes and no deletes."""
import argparse, pathlib, re, subprocess, urllib.request, urllib.error

parser=argparse.ArgumentParser()
parser.add_argument('--endpoint', required=True)
parser.add_argument('--destination', required=True)
parser.add_argument('--public-base', help='Verify each object by anonymous HTTPS GET after upload')
parser.add_argument('--upload', action='store_true')
args=parser.parse_args()
if not args.endpoint.startswith('https://') or not args.destination.startswith('s3://'):
    parser.error('HTTPS endpoint and s3:// destination required')
if args.public_base and not args.public_base.startswith('https://'):
    parser.error('HTTPS public base required')
assets=pathlib.Path(__file__).resolve().parents[1]/'web/dist/assets'
types={'js':'text/javascript','css':'text/css','woff2':'font/woff2','svg':'image/svg+xml','png':'image/png','webp':'image/webp'}
files=[f for f in assets.iterdir() if f.is_file() and not f.is_symlink() and re.fullmatch(r'[A-Za-z0-9_.-]+-[A-Za-z0-9_-]{8}\.(?:js|css|woff2|svg|png|webp)',f.name)]
if not any(f.suffix=='.js' for f in files): raise SystemExit('Missing Vite JS build')
for f in sorted(files):
    target=args.destination.rstrip('/')+'/'+f.name
    if not args.upload:
        print(f.name)
    if args.upload:
        if args.public_base:
            url=args.public_base.rstrip('/')+'/'+f.name
            try:
                with urllib.request.urlopen(url,timeout=30) as response:
                    if response.url.startswith('https://') and response.read(f.stat().st_size+1)==f.read_bytes():
                        continue
            except urllib.error.HTTPError as exc:
                if exc.code not in (403,404):
                    raise
        if subprocess.run(['aws','--endpoint-url',args.endpoint,'s3','cp',str(f),target,'--content-type',types[f.suffix[1:]],'--cache-control','public,max-age=31536000,immutable'],check=False,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL).returncode:
            raise SystemExit('Asset upload failed')
        if args.public_base:
            with urllib.request.urlopen(args.public_base.rstrip('/')+'/'+f.name, timeout=30) as response:
                if not response.url.startswith('https://') or response.read(f.stat().st_size+1) != f.read_bytes():
                    raise SystemExit('Public asset verification failed: '+f.name)
