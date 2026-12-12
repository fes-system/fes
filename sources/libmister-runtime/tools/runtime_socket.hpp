// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include "daemon/menu_frame_transport.hpp"
#include "daemon/json.hpp"
#include <chrono>
#include <cstring>
#include <stdexcept>
#include <sys/socket.h>
#include <sys/un.h>
#include <unistd.h>

namespace runtime_socket {
using namespace mister::daemon;
inline const json::Value* Find(const json::Value& object,const char* name) {
 for(const auto& member:object.object)if(member.first==name)return &member.second;
 return nullptr;
}
inline const json::Value& Field(const json::Value& object,const char* name) {
 if(const auto* value=Find(object,name))return *value;
 throw std::runtime_error(std::string("missing response field: ")+name);
}
inline std::uint64_t Number(const json::Value& value) {
 if(value.type==json::Type::unsigned_integer)return value.unsigned_value;
 if(value.type==json::Type::integer&&value.integer_value>=0)return value.integer_value;
 throw std::runtime_error("invalid unsigned response value");
}
inline std::string Quote(const std::string& value) {
 std::string output="\"";const char* hex="0123456789abcdef";
 for(unsigned char c:value){
  if(c=='"'||c=='\\'){output+='\\';output+=c;}
  else if(c<32){output+="\\u00";output+=hex[c>>4];output+=hex[c&15];}
  else output+=c;
 }
 return output+'"';
}
inline void Check(const mister::Error& error){if(!error.ok())throw std::runtime_error(error.message);}
inline json::Value Response(const ReceivedFrame& frame) {
 json::Value value;std::string message;
 if(!json::ParseResponse(frame.line,&value,&message))throw std::runtime_error(message);
 const auto& ok=Field(value,"ok");
 if(ok.type!=json::Type::boolean||!ok.boolean_value)throw std::runtime_error("request rejected: "+frame.line);
 return value;
}
inline FrameDeadline Deadline(){return std::chrono::steady_clock::now()+std::chrono::seconds(60);}
class Connection {
public:
 explicit Connection(const std::string& path){
  sockaddr_un address{};address.sun_family=AF_UNIX;
  if(path.empty()||path.size()>=sizeof(address.sun_path))throw std::runtime_error("invalid socket path");
  std::memcpy(address.sun_path,path.c_str(),path.size()+1);
  fd_=socket(AF_UNIX,SOCK_STREAM|SOCK_CLOEXEC,0);if(fd_<0)throw std::runtime_error("create socket failed");
  if(connect(fd_,reinterpret_cast<sockaddr*>(&address),sizeof(address))<0){close(fd_);fd_=-1;throw std::runtime_error("connect socket failed");}
 }
 ~Connection(){if(fd_>=0)close(fd_);}
 int fd() const{return fd_;}
 Connection(const Connection&)=delete;
 Connection& operator=(const Connection&)=delete;
private:int fd_=-1;
};
inline ReceivedFrame ExchangeFrame(const std::string& socket,const std::string& request){
 Connection connection(socket);Check(SendFrame(connection.fd(),request,-1,Deadline()));
 ReceivedFrame response;Check(ReceiveFrame(connection.fd(),Deadline(),&response));
 return response;
}
inline json::Value Exchange(const std::string& socket,const std::string& request){
 auto response=ExchangeFrame(socket,request);
 if(!response.fds.empty())throw std::runtime_error("unexpected response descriptor");
 return Response(response);
}
} // namespace runtime_socket
