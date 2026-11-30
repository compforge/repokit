interface Reader { read(): void }
class Stream implements Reader { read() {} }
class FileStream extends Stream {}
class OtherStream implements Reader { read() {} }
