#pragma once
// Serialized on the main CoreBluetooth delegate queue. Never retain Swift buffers.
int MileOpen(const char *vin, const void *key, int length);
void MileClose(int handle);
int MileRun(int handle, const char *operation, int a, int b);
int MileReceive(int handle, const void *data, int length);
int MileNext(int handle, void *data, int capacity);
void MileWritten(int handle);
char *MileResult(int handle);
void MileFree(char *buffer);
