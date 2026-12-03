export namespace config {
	
	export class Config {
	    relayHost: string;
	    relayPort: number;
	    tunnelTls: boolean;
	    tunnelCertFile: string;
	    tunnelKeyFile: string;
	    advertiseHost: string;
	    workerName: string;
	    hubHost: string;
	    hubPort: number;
	    connectionMode: string;
	    tcpipStartAddress: string;
	    tcpipEndAddress: string;
	    tcpipPort: string;
	    deviceId: string;
	
	    static createFrom(source: any = {}) {
	        return new Config(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.relayHost = source["relayHost"];
	        this.relayPort = source["relayPort"];
	        this.tunnelTls = source["tunnelTls"];
	        this.tunnelCertFile = source["tunnelCertFile"];
	        this.tunnelKeyFile = source["tunnelKeyFile"];
	        this.advertiseHost = source["advertiseHost"];
	        this.workerName = source["workerName"];
	        this.hubHost = source["hubHost"];
	        this.hubPort = source["hubPort"];
	        this.connectionMode = source["connectionMode"];
	        this.tcpipStartAddress = source["tcpipStartAddress"];
	        this.tcpipEndAddress = source["tcpipEndAddress"];
	        this.tcpipPort = source["tcpipPort"];
	        this.deviceId = source["deviceId"];
	    }
	}

}

export namespace device {
	
	export class DeviceInfo {
	    serialNumber: string;
	    androidVersion: string;
	    deviceModel: string;
	    deviceName: string;
	    connectionType: string;
	    connectionAddress: string;
	
	    static createFrom(source: any = {}) {
	        return new DeviceInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.serialNumber = source["serialNumber"];
	        this.androidVersion = source["androidVersion"];
	        this.deviceModel = source["deviceModel"];
	        this.deviceName = source["deviceName"];
	        this.connectionType = source["connectionType"];
	        this.connectionAddress = source["connectionAddress"];
	    }
	}

}

