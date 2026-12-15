import os, pathlib, tempfile, subprocess, time, socket, hashlib, struct, sqlite3, threading, sys, shutil
# Run only in fresh network AND private mount namespaces:
# unshare -n -m --propagation private python3 test_unit/openvpn_reject_integration.py PANEL OPENVPN
assert os.readlink("/proc/self/ns/net") != os.readlink("/proc/1/ns/net"), "network namespace required"
assert os.readlink("/proc/self/ns/mnt") != os.readlink("/proc/1/ns/mnt"), "mount namespace required"
helper=pathlib.Path(sys.argv[1]).resolve()
ovpn=str(pathlib.Path(sys.argv[2]).resolve())
assert helper.is_file()
d=pathlib.Path(tempfile.mkdtemp(prefix="ovpn-reject-lab-"))
print("Isolated lab",d,flush=True)
procs=[]
passed=False
def run(*args):
 subprocess.run(args,check=True,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
def launch(name,conf):
 f=open(d/(name+".log"),"w")
 p=subprocess.Popen([ovpn,"--config",str(conf)],stdout=f,stderr=subprocess.STDOUT)
 f.close();procs.append(p);return p
def waitlog(name,needle,seconds=15):
 p=d/(name+".log"); end=time.monotonic()+seconds
 while time.monotonic()<end:
  if p.exists() and needle in p.read_text(errors="replace"): return True
  time.sleep(.15)
 return False
def stop(p):
 if p.poll() is None:
  p.terminate()
  try:p.wait(7)
  except subprocess.TimeoutExpired:p.kill();p.wait()
def check(x,msg):
 if not x:raise RuntimeError(msg)
try:
 run("ip","link","set","lo","up")
 run("openssl","req","-x509","-newkey","rsa:2048","-nodes","-days","1","-subj","/CN=RejectLabCA","-keyout",str(d/"ca.key"),"-out",str(d/"ca.crt"))
 run("openssl","req","-new","-newkey","rsa:2048","-nodes","-subj","/CN=RejectLabServer","-keyout",str(d/"server.key"),"-out",str(d/"server.csr"))
 (d/"ext").write_text("extendedKeyUsage=serverAuth\nkeyUsage=digitalSignature,keyEncipherment\n")
 run("openssl","x509","-req","-in",str(d/"server.csr"),"-CA",str(d/"ca.crt"),"-CAkey",str(d/"ca.key"),"-CAcreateserial","-days","1","-extfile",str(d/"ext"),"-out",str(d/"server.crt"))
 (d/"creds").write_text("alice\nfixture-password\n")
 # Use the actual compiled hooks and a local RADIUS fixture. Bind mounts
 # are confined to this private mount namespace; live files are untouched.
 (d/"etc").mkdir()
 (d/"etc"/"server-1").mkdir()
 (d/"run").mkdir()
 run("mount","--bind",str(d/"etc"),"/etc/openvpn")
 run("mount","--bind",str(d/"run"),"/var/run/openvpn")
 cfg=d/"etc"/"server-1"
 secret=b"reject-lab-radius-fixture"
 with sqlite3.connect(d/"stargate-ui.db") as db:
  db.execute("CREATE TABLE settings(key text,value text)")
  db.execute("INSERT INTO settings VALUES(?,?)",("radiusSecret",secret.decode()))
 def radius(sock,code):
  while True:
   data,peer=sock.recvfrom(65535)
   if len(data)<20: continue
   head=struct.pack("!BBH",code,data[1],20)
   sock.sendto(head+hashlib.md5(head+data[4:20]+secret).digest(),peer)
 for port,code in [(1812,2),(1813,5)]:
  sock=socket.socket(socket.AF_INET,socket.SOCK_DGRAM);sock.bind(("127.0.0.1",port))
  threading.Thread(target=radius,args=(sock,code),daemon=True).start()
 for proto,subnet,dev in [("tcp","10.3.0.0","labsrv0"),("udp","10.2.0.0","labsrv1")]:
  (cfg/("blocks-"+proto)).mkdir()
  (cfg/("blocks-"+proto)/"alice").write_text("255.255.255.0 "+subnet[:-1]+"2\n")
  (cfg/("strategy-"+proto)).write_text("reject\n")
  conf=d/("server-"+proto+".conf")
  conf.write_text(f"""local 127.0.0.1
port 21150
proto {'tcp-server' if proto=='tcp' else 'udp'}
dev {dev}
dev-type tun
topology subnet
server {subnet} 255.255.255.0
ca {d/'ca.crt'}
cert {d/'server.crt'}
key {d/'server.key'}
dh none
verify-client-cert none
username-as-common-name
script-security 3
setenv stargate_transport {proto}
setenv VPNUI_DB_FOLDER {d}
auth-user-pass-verify "{helper} openvpn-auth 1" via-file
client-connect "{helper} openvpn-connect 1"
client-disconnect "{helper} openvpn-disconnect 1"
status /var/run/openvpn/status-1-{proto}.log 5
status-version 3
keepalive 10 120
verb 4
""")
  launch("server-"+proto,conf)
  check(waitlog("server-"+proto,"Initialization Sequence Completed"),"server startup "+proto)
 def client(name,proto):
  conf=d/(name+".conf");conf.write_text(f"""client
dev {name}
dev-type tun
proto {'tcp-client' if proto=='tcp' else 'udp'}
remote 127.0.0.1 21150
nobind
ca {d/'ca.crt'}
remote-cert-tls server
auth-user-pass {d/'creds'}
auth-retry none
connect-retry 1
connect-retry-max 1
route-noexec
ifconfig-noexec
verb 4
""")
  return launch(name,conf)
 first=client("labcli0","tcp")
 check(waitlog("labcli0","Initialization Sequence Completed"),"first client failed")
 second=client("labcli1","tcp")
 # Let the genuine disconnect occur while the second TCP auth is deferred.
 time.sleep(3)
 check(second.poll() is None and not waitlog("labcli1","AUTH_FAILED",.2),"grace not applied")
 stop(first)
 check(waitlog("labcli1","Initialization Sequence Completed",15),"same-transport reconnect did not complete during grace")
 first=second
 third=client("labcli2","udp")
 check(waitlog("labcli2","AUTH_FAILED",30),"cross-transport dial was not refused after grace")
 check(first.poll() is None,"first TCP was disconnected by UDP")
 # Wait for the authoritative status snapshot and retry with a third TCP source port.
 deadline=time.monotonic()+25
 while time.monotonic()<deadline and "CLIENT_LIST\talice\t" not in (d/"run"/"status-1-tcp.log").read_text(): time.sleep(.25)
 check("CLIENT_LIST\talice\t" in (d/"run"/"status-1-tcp.log").read_text(),"incumbent absent from status snapshot")
 fourth=client("labcli3","tcp")
 check(waitlog("labcli3","AUTH_FAILED",30),"second TCP after status refresh was not refused")
 check("previous active sessions" not in (d/"server-tcp.log").read_text(),"native eviction happened")
 check(first.poll() is None,"incumbent died")
 fifth=client("labcli4","udp")
 time.sleep(3)
 stop(first)
 check(waitlog("labcli4","Initialization Sequence Completed"),"new UDP after release was refused")
 import json
 v=json.loads((cfg/"reject-violations"/"alice").read_text())
 check(v["total"]==2 and v["consecutive"]==0,"violation count or streak reset incorrect")
 passed=True
 print("PASS real panel hooks with OpenVPN and isolated RADIUS: first client survived TCP and UDP duplicate attempts; new UDP connected after release",flush=True)
except Exception as e:
 print("FAIL",e,flush=True)
 for f in d.glob("*.log"):
  print(f.name,"\n", "\n".join(f.read_text(errors="replace").splitlines()[-24:]),flush=True)
 raise
finally:
 for p in reversed(procs):stop(p)
 if passed:
  subprocess.run(["umount","/var/run/openvpn"],check=True)
  subprocess.run(["umount","/etc/openvpn"],check=True)
  shutil.rmtree(d)
