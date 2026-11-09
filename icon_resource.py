"""Generate the default vector-like bookshelf icon and stamp a Windows EXE.
Usage: python icon_resource.py MediaShelf.exe [custom.ico]
No third-party packages required; resource stamping runs on Windows.
"""
import ctypes, struct, sys, zlib
from pathlib import Path

def png(n):
    rows=[]
    for y in range(n):
        row=bytearray()
        for x in range(n):
            X,Y=x*64/n,y*64/n
            c=(24,38,48,255)
            if (X<5 or X>59) and (Y<5 or Y>59): c=(0,0,0,0)
            if 10<=X<=54 and 47<=Y<=52: c=(226,236,241,255)
            if 13<=X<=23 and 15<=Y<=44:c=(112,180,229,255)
            if 26<=X<=35 and 10<=Y<=44:c=(184,233,134,255)
            if 39<=X<=50 and 19<=Y<=44:c=(242,191,83,255)
            if 17<=X<=19 and 20<=Y<=36:c=(223,242,255,255)
            row.extend(c)
        rows.append(b'\0'+row)
    def chunk(t,d):return struct.pack('>I',len(d))+t+d+struct.pack('>I',zlib.crc32(t+d)&0xffffffff)
    return b'\x89PNG\r\n\x1a\n'+chunk(b'IHDR',struct.pack('>IIBBBBB',n,n,8,6,0,0,0))+chunk(b'IDAT',zlib.compress(b''.join(rows)))+chunk(b'IEND',b'')

def default_icon(path):
    sizes=[16,32,48,256];images=[png(n) for n in sizes];offset=6+16*len(images);entries=[]
    for n,data in zip(sizes,images):
        entries.append(struct.pack('<BBBBHHII',n%256,n%256,0,0,1,32,len(data),offset));offset+=len(data)
    path.write_bytes(struct.pack('<HHH',0,1,len(images))+b''.join(entries)+b''.join(images))

def stamp(exe,icon):
    data=icon.read_bytes();reserved,typ,count=struct.unpack_from('<HHH',data)
    if reserved or typ!=1 or not count:raise ValueError('Invalid ICO')
    k=ctypes.WinDLL('kernel32',use_last_error=True)
    k.BeginUpdateResourceW.argtypes=[ctypes.c_wchar_p,ctypes.c_int];k.BeginUpdateResourceW.restype=ctypes.c_void_p
    k.UpdateResourceW.argtypes=[ctypes.c_void_p,ctypes.c_void_p,ctypes.c_void_p,ctypes.c_ushort,ctypes.c_void_p,ctypes.c_uint];k.UpdateResourceW.restype=ctypes.c_int
    k.EndUpdateResourceW.argtypes=[ctypes.c_void_p,ctypes.c_int];k.EndUpdateResourceW.restype=ctypes.c_int
    handle=k.BeginUpdateResourceW(str(exe.resolve()),False)
    if not handle:raise ctypes.WinError(ctypes.get_last_error())
    try:
        group=struct.pack('<HHH',0,1,count)
        for i in range(count):
            entry=data[6+16*i:22+16*i];n,offset=struct.unpack_from('<II',entry,8);image=data[offset:offset+n]
            if len(image)!=n:raise ValueError('Truncated ICO')
            buf=ctypes.create_string_buffer(image)
            if not k.UpdateResourceW(handle,3,i+1,0,buf,len(image)):raise ctypes.WinError(ctypes.get_last_error())
            group+=entry[:12]+struct.pack('<H',i+1)
        buf=ctypes.create_string_buffer(group)
        if not k.UpdateResourceW(handle,14,101,0,buf,len(group)):raise ctypes.WinError(ctypes.get_last_error())
    except:
        k.EndUpdateResourceW(handle,True);raise
    if not k.EndUpdateResourceW(handle,False):raise ctypes.WinError(ctypes.get_last_error())

if __name__=='__main__':
    icon=Path(sys.argv[2]) if len(sys.argv)>2 else Path(__file__).with_name('MediaShelf.ico')
    if len(sys.argv)<=2:default_icon(icon)
    stamp(Path(sys.argv[1]),icon)
